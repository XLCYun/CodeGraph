"""Inspect all local archives, or test the public CLI from pinned checksums."""
import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import stat
import struct
import subprocess
import tarfile
import tempfile
import urllib.request
import zipfile


def require(condition, message):
    if not condition:
        raise ValueError(message)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def digest_stream(stream):
    h = hashlib.sha256()
    for chunk in iter(lambda: stream.read(1024 * 1024), b""):
        h.update(chunk)
    return h.hexdigest()


def digest_file(path):
    with path.open("rb") as stream:
        return digest_stream(stream)


def verify_bundle(path, entry, spec):
    """Compare every stream against the build-time registry, without extracting."""
    require(digest_file(path) == spec["archiveSha256"], path.name)
    with path.open("rb") as stream:
        verify_members(stream, path.name, entry, spec)


def verify_members(stream, name, entry, spec, keep_entry=False):
    require(entry not in spec.get("resources", {}), "resource shadows entry")
    files = {entry: spec["binarySha256"], **spec.get("resources", {})}
    exe = None

    def check(filename, source):
        nonlocal exe
        with source:
            require(filename in files, filename)
            if filename == entry and keep_entry:
                exe = source.read()
                digest = sha(exe)
            else:
                digest = digest_stream(source)
            require(files.pop(filename) == digest, filename)

    if name.endswith(".zip"):
        with zipfile.ZipFile(stream) as z:
            for item in z.infolist():
                if item.is_dir():
                    continue
                require(stat.S_IFMT(item.external_attr >> 16) in (0, stat.S_IFREG), item.filename)
                check(item.filename, z.open(item))
    else:
        with tarfile.open(fileobj=stream, mode="r:gz") as z:
            for item in z:
                if item.isdir():
                    continue
                require(item.isfile() and (item.name != entry or item.mode & 0o111), item.name)
                check(item.name, z.extractfile(item))
    require(not files, "missing resource")
    return exe


def binary(asset, data):
    name, entry = asset["name"], asset["entrypoint"]
    require(sha(data) == asset["sha256"] and len(data) == asset["size"], name)
    exe = verify_members(io.BytesIO(data), name, entry, asset, keep_entry=True)
    arm = asset["arch"] == "arm64"
    if asset["os"] == "darwin":
        header = struct.unpack_from("<II", exe)
        require(header == (0xFEEDFACF, 0x0100000C if arm else 0x01000007), name)
    elif asset["os"] == "linux":
        require(exe[:6] == b"\x7fELF\x02\x01" and
                struct.unpack_from("<H", exe, 18)[0] == (183 if arm else 62), name)
    else:
        offset, = struct.unpack_from("<I", exe, 60)
        require(exe[offset:offset+4] == b"PE\0\0" and
                struct.unpack_from("<H", exe, offset + 4)[0] == (0xAA64 if arm else 0x8664), name)
    return exe


def exercise(cli, analyzer, version, platform, root):
    project = root / "project"
    project.mkdir()
    (project / "go.mod").write_text("module example.org/verify\n\ngo 1.18\n")
    (project / "run.go").write_text("package demo\nfunc Run() { Save() }\n")
    (project / "save.go").write_text("package demo\nfunc Save() {}\n")
    cache = root / "cache"
    cache.mkdir()
    env = dict(os.environ, HOME=str(cache), LOCALAPPDATA=str(cache),
               XDG_CACHE_HOME=str(cache), GOTOOLCHAIN="local", GOPROXY="off", GOENV="off")
    for key in ("GH_TOKEN", "GITHUB_TOKEN"):
        env.pop(key, None)

    def run(*flags, missing=False):
        p = subprocess.run([cli, "build", project, *flags], env=env, capture_output=True, timeout=150)
        if missing:
            require(p.returncode == 1 and not p.stdout and
                    json.loads(p.stderr)["code"] == "analysis_failed", "expected missing pack")
            return
        require(p.returncode == 0 and not p.stderr, p.stderr.decode(errors="replace"))
        graph = json.loads(p.stdout)
        call, = [edge for edge in graph["relations"] if edge["kind"] == "call"]
        target = graph["objects"][call["targetId"]]
        require(not graph["issues"] and target["name"] == "Save" and
                target["declarations"][0]["file"] == "save.go", "unexpected binding")

    run("--offline", missing=True)
    run()
    installed, = cache.rglob(analyzer["entrypoint"])
    suffix = Path("codegraph/analyzers/go") / version / platform / analyzer["binarySha256"] / analyzer["entrypoint"]
    require(installed.parts[-len(suffix.parts):] == suffix.parts and
            sha(installed.read_bytes()) == analyzer["binarySha256"], "unexpected cached analyzer")
    env["HTTPS_PROXY"] = "http://127.0.0.1:1"
    env["NO_PROXY"] = ""
    run("--offline")
    installed.write_bytes(b"invalid")
    run("--offline", missing=True)
    print(platform, "cold offline miss, public download, verified cache, offline reuse, tamper rejection OK")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("checksums", type=Path, help="<analyzer-go-v...>/SHA256SUMS")
    parser.add_argument("--public", metavar="OS_ARCH", help="run a real download on this host")
    args = parser.parse_args()
    directory = args.checksums.parent
    tag = directory.name
    sums = {name: digest for digest, name in
            (line.split() for line in args.checksums.read_text().splitlines())}

    def fetch(name):
        require(name in sums and Path(name).name == name, "missing trusted digest")
        if args.public:
            url = f"https://github.com/XLCYun/CodeGraph/releases/download/{tag}/{name}"
            with urllib.request.urlopen(url, timeout=90) as response:
                data = response.read()
        else:
            data = (directory / name).read_bytes()
        require(sha(data) == sums[name], f"checksum mismatch for {name}")
        return data

    manifest = json.loads(fetch("manifest.json"))
    version = manifest["version"]
    require(tag == f"analyzer-go-v{version}" and manifest["id"] == "go" and
            manifest["protocolMajor"] == 1, "unexpected release identity")
    assets = manifest["assets"]
    matrix = {(a["os"] + "_" + a["arch"], a["role"]): a for a in assets}
    platforms = [o + "_" + a for o in ("darwin", "linux", "windows") for a in ("amd64", "arm64")]
    require(len(assets) == 12 and set(matrix) == {(p, r) for p in platforms for r in ("cli", "analyzer")},
            "expected six complete pairs")
    # RC1 predates the planner. Every new pair carries the CLI's trusted
    # host registry as a separately checksummed artifact.
    if version != "0.1.0-rc.1":
        for host in platforms:
            registry = json.loads(fetch(f"registry_{host}.json"))
            require(registry["platform"] == host and registry["protocol"] == 1,
                    "registry does not match target")
            spec, = registry["packs"]
            pack = matrix[host, "analyzer"]
            require(spec["id"] == manifest["id"] and spec["version"] == version
                    and spec["languages"] == manifest["languages"]
                    and spec["archiveSha256"] == pack["sha256"]
                    and spec["binarySha256"] == pack["binarySha256"], "unmatched registry")
    if not args.public:
        for asset in assets:
            binary(asset, fetch(asset["name"]))
        for name in sums:
            if name not in {a["name"] for a in assets}:
                fetch(name)
        print(tag, "12 archives, entry names, executable formats, sizes and SHA-256 OK")
        return

    host = "_".join(subprocess.check_output(["go", "env", "GOHOSTOS", "GOHOSTARCH"],
                                            text=True).splitlines())
    require(host == args.public, f"expected {args.public}, got {host}")
    asset = matrix[host, "cli"]
    with tempfile.TemporaryDirectory() as work:
        root = Path(work)
        cli = root / ("codegraph.exe" if os.name == "nt" else "codegraph")
        cli.write_bytes(binary(asset, fetch(asset["name"])))
        cli.chmod(0o700)
        exercise(cli, matrix[host, "analyzer"], version, host, root)


if __name__ == "__main__":
    main()
