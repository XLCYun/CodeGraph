"""Build the independent TypeScript pack, optionally adding it to a Go CLI."""
import argparse
import gzip
import json
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import zipfile

from verify_release import digest_file, verify_bundle

ROOT = Path(__file__).resolve().parents[1]
SOURCE = ROOT / "analyzers/typescript"
RUNTIME = json.loads((SOURCE / "runtime.json").read_text())
HOSTS = [f"{system}_{arch}" for system in ("darwin", "linux", "windows") for arch in ("amd64", "arm64")]


def fetch(cache, url, sha):
    path = cache / url.rsplit("/", 1)[-1]
    if not path.exists():
        cache.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=cache) as tmp:
            data = Path(tmp) / "asset"
            subprocess.run(["curl", "-fsSL", "--retry", "3", "-o", data, url], check=True)
            if digest_file(data) != sha:
                raise ValueError(f"Bad download digest for {path.name}")
            data.replace(path)
    if digest_file(path) != sha:
        raise ValueError(f"Bad cached digest for {path.name}")
    return path


def copy(stream, dest):
    with stream, dest.open("wb") as out:
        shutil.copyfileobj(stream, out)


def runtime(cache, dest, system, arch):
    osname = "win" if system == "windows" else system
    arch = "x64" if arch == "amd64" else arch
    version = RUNTIME["node"]
    base = f"node-v{version}-{osname}-{arch}"
    suffix = {"windows": ".zip", "linux": ".tar.xz", "darwin": ".tar.gz"}[system]
    archive = fetch(cache, f"https://nodejs.org/dist/v{version}/{base}{suffix}", RUNTIME["archives"][base + suffix])
    if system == "windows":
        with zipfile.ZipFile(archive) as node:
            copy(node.open(base + "/node.exe"), dest / "node.exe")
            copy(node.open(base + "/LICENSE"), dest / "NODE-LICENSE")
    else:
        with tarfile.open(archive) as node:
            copy(node.extractfile(base + "/bin/node"), dest / "node")
            copy(node.extractfile(base + "/LICENSE"), dest / "NODE-LICENSE")
        (dest / "node").chmod(0o755)
    ts = fetch(cache, f"https://registry.npmjs.org/typescript/-/typescript-{RUNTIME['typescript']}.tgz",
               RUNTIME["compilerSHA256"])
    with tarfile.open(ts) as compiler:
        for member in compiler:
            name = Path(member.name).name
            if member.name in ("package/LICENSE.txt", "package/ThirdPartyNoticeText.txt", "package/lib/typescript.js") or (
                member.name == "package/lib/" + name and name.endswith(".d.ts") and name.startswith("lib.")
            ):
                copy(compiler.extractfile(member), dest / name)
    for source in SOURCE.glob("*.cjs"):
        shutil.copyfile(source, dest / source.name)
    goroot = Path(subprocess.check_output(["go", "env", "GOROOT"], text=True).strip())
    shutil.copyfile(goroot / "LICENSE", dest / "GO-LICENSE")


def archive(path, folder, files):
    if path.suffix == ".zip":
        with zipfile.ZipFile(path, "w") as z:
            for name in files:
                with (folder / name).open("rb") as src:
                    item = zipfile.ZipInfo(name)
                    item.compress_type = zipfile.ZIP_DEFLATED
                    item.file_size = os.fstat(src.fileno()).st_size
                    with z.open(item, "w") as dest:
                        shutil.copyfileobj(src, dest)
    else:
        with gzip.GzipFile(str(path), "wb", compresslevel=3, mtime=0) as gz, tarfile.open(
            fileobj=gz, mode="w"
        ) as tar:
            for name in files:
                info = tarfile.TarInfo(name)
                info.mode = 0o755 if (folder / name).stat().st_mode & 0o111 else 0o644
                info.size = (folder / name).stat().st_size
                with (folder / name).open("rb") as src:
                    tar.addfile(info, src)


def build(host, cache, folder, out, with_go):
    system, arch = host.split("_")
    suffix = ".exe" if system == "windows" else ""
    entry = "codegraph-typescript" + suffix
    spec = json.loads((SOURCE / "pack.json").read_text())
    registry = {"protocol": 1, "platform": host, "packs": []}
    out.mkdir(parents=True, exist_ok=True)
    folder.mkdir(parents=True, exist_ok=True)
    if with_go:
        subprocess.run(["go", "run", "./tools/build", "-analyzer-only", "-bin", folder, "-out", out], check=True)
        registry = json.loads((out / "registry.json").read_text())
    env = dict(os.environ, CGO_ENABLED="0", GOOS=system, GOARCH=arch, GOWORK="off", GOTOOLCHAIN="local")
    with tempfile.TemporaryDirectory(dir=folder) as tmp:
        launcher = Path(tmp) / entry
        subprocess.run(["go", "build", "-buildvcs=false", "-trimpath", "-o", launcher,
                        "./analyzers/typescript/launcher"], env=env, check=True)
        staging = Path(tmp) / "codegraph-typescript.d"
        staging.mkdir()
        runtime(cache, staging, system, arch)
        dest = folder / staging.name
        if dest.exists():
            dest.rename(Path(tmp) / "previous")
        staging.rename(dest)
        launcher.replace(folder / entry)
    spec["resources"] = {p.relative_to(folder).as_posix(): digest_file(p) for p in sorted(dest.iterdir())}
    spec["binarySha256"] = digest_file(folder / entry)
    asset = out / (f"codegraph-typescript_{spec['version']}_{host}" + (".zip" if suffix else ".tar.gz"))
    archive(asset, folder, [entry, *spec["resources"]])
    spec["archiveSha256"] = digest_file(asset)
    verify_bundle(asset, entry, spec)
    registry["packs"].append(spec)
    manifest = out / f"registry_{host}.json"
    manifest.write_text(json.dumps(registry, indent=2) + "\n")
    if with_go:
        subprocess.run(["go", "run", "./tools/build", "-cli-only", "-registry", manifest, "-bin", folder], check=True)
    print(host, len(spec["resources"]), "resources verified", asset, flush=True)


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    mode = ap.add_mutually_exclusive_group()
    mode.add_argument("--with-go", action="store_true", help="also build the host CLI with Go and TypeScript")
    mode.add_argument("--matrix", action="store_true", help="build standalone packs for all six hosts")
    ap.add_argument("--cache", type=Path, default=ROOT / "dist/inputs")
    ap.add_argument("--bin", type=Path, default=ROOT / "bin")
    ap.add_argument("--out", type=Path, default=ROOT / "dist/typescript")
    args = ap.parse_args()
    os.chdir(ROOT)
    current = "_".join(subprocess.check_output(["go", "env", "GOHOSTOS", "GOHOSTARCH"], text=True).split())
    for host in HOSTS if args.matrix else [current]:
        build(host, args.cache, args.bin / host if args.matrix else args.bin, args.out, args.with_go)
