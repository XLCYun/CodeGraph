"""Build a Java support pack and optionally register it with the host CLI."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import zipfile

from pack_support import archive, fetch
from verify_release import digest_file, verify_bundle

ROOT = Path(__file__).resolve().parents[1]
SOURCE = ROOT / "analyzers/java"
MAVEN = "https://repo.maven.apache.org/maven2/org/apache/maven/apache-maven/3.9.11/apache-maven-3.9.11-bin.tar.gz"
MAVEN_ARCHIVE = "https://archive.apache.org/dist/maven/maven-3/3.9.11/binaries/apache-maven-3.9.11-bin.tar.gz"
MAVEN_SHA = "4b7195b6a4f5c81af4c0212677a32ee8143643401bc6e1e8412e6b06ea82beac"
TOOLING = "https://repo.gradle.org/gradle/libs-releases/org/gradle/gradle-tooling-api/8.14.3/gradle-tooling-api-8.14.3.jar"
LIBRARIES = ("maven-model", "maven-model-builder", "maven-artifact", "maven-builder-support",
             "plexus-utils", "plexus-interpolation", "javax.inject", "gson", "slf4j-api")


def compile_analyzer(cache, lib):
    try:
        maven = fetch(cache, MAVEN, MAVEN_SHA)
    except subprocess.CalledProcessError:
        # Shared runner IPs can be rate limited. Never retry a digest mismatch.
        maven = fetch(cache, MAVEN_ARCHIVE, MAVEN_SHA)
    tooling = fetch(cache, TOOLING, "bc17bb555cfcc6ce639f71ac6d4eb8d6e8de5eb6b0abb1fec7608d984586b1be")
    shutil.copyfile(tooling, lib / tooling.name)
    with tarfile.open(maven) as dist:
        for item in dist:
            name = Path(item.name).name
            if name in ("LICENSE", "NOTICE") or (item.isfile() and
                    (name.removesuffix(".license") in LIBRARIES or
                     name.endswith(".jar") and name.rsplit("-", 1)[0] in LIBRARIES)):
                with dist.extractfile(item) as data:
                    (lib / name).write_bytes(data.read())
    go = Path(subprocess.check_output(["go", "env", "GOROOT"], text=True).strip())
    shutil.copyfile(go / "LICENSE", lib / "GO-LICENSE")
    with tempfile.TemporaryDirectory() as tmp:
        classes = Path(tmp)
        subprocess.run(["javac", "-proc:none", "--release", "17", "-encoding", "UTF-8",
                        "-d", classes, "-cp", str(lib / "*"), *sorted(SOURCE.rglob("*.java"))], check=True)
        with zipfile.ZipFile(lib / "codegraph.jar", "w") as jar:
            for path in sorted(classes.rglob("*.class")):
                jar.writestr(zipfile.ZipInfo(path.relative_to(classes).as_posix()), path.read_bytes())
    for script in SOURCE.glob("*.gradle"):
        shutil.copyfile(script, lib / script.name)


def build(host, lib, folder, out, registry):
    system, arch = host.split("_")
    entry = "codegraph-java" + (".exe" if system == "windows" else "")
    spec = json.loads((SOURCE / "pack.json").read_text())
    env = dict(os.environ, CGO_ENABLED="0", GOOS=system, GOARCH=arch, GOWORK="off", GOTOOLCHAIN="local")
    folder.mkdir(parents=True, exist_ok=True)
    out.mkdir(parents=True, exist_ok=True)
    jars = ",".join(sorted(p.name for p in lib.glob("*.jar")))
    dest = folder / lib.name
    with tempfile.TemporaryDirectory(dir=folder) as tmp:
        launcher = Path(tmp) / entry
        subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", "-ldflags", "-X main.jars=" + jars,
                        "-o", launcher, "./analyzers/java"], env=env, check=True)
        staging = shutil.copytree(lib, Path(tmp) / lib.name)
        if dest.exists():
            dest.rename(Path(tmp) / "previous")
        staging.rename(dest)
        launcher.replace(folder / entry)
    spec["resources"] = {p.relative_to(folder).as_posix(): digest_file(p) for p in sorted(dest.iterdir())}
    spec["binarySha256"] = digest_file(folder / entry)
    asset = out / (f"codegraph-java_{spec['version']}_{host}" + (".zip" if system == "windows" else ".tar.gz"))
    archive(asset, folder, [entry, *spec["resources"]])
    spec["archiveSha256"] = digest_file(asset)
    verify_bundle(asset, entry, spec)
    manifest = out / f"registry_{host}.json"
    registry = registry or {"protocol": 1, "platform": host, "packs": []}
    registry["packs"].append(spec)
    manifest.write_text(json.dumps(registry, indent=2) + "\n")
    print(host, len(spec["resources"]), "resources verified", asset, flush=True)
    return manifest


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    mode = ap.add_mutually_exclusive_group()
    mode.add_argument("--with-go", action="store_true", help="build a host CLI with Go and Java")
    mode.add_argument("--registry", type=Path, help="add Java to this host registry and build the CLI")
    mode.add_argument("--matrix", action="store_true", help="build all six standalone packs")
    ap.add_argument("--cache", type=Path, default=ROOT / "dist/inputs")
    ap.add_argument("--bin", type=Path, default=ROOT / "bin")
    ap.add_argument("--out", type=Path, default=ROOT / "dist/java")
    args = ap.parse_args()
    os.chdir(ROOT)
    if args.with_go:
        subprocess.run(["go", "run", "./tools/build", "-analyzer-only", "-bin", args.bin,
                        "-out", args.out], check=True)
        args.registry = args.out / "registry.json"
    current = "_".join(subprocess.check_output(["go", "env", "GOHOSTOS", "GOHOSTARCH"], text=True).split())
    hosts = [f"{s}_{a}" for s in ("darwin", "linux", "windows") for a in ("amd64", "arm64")]
    with tempfile.TemporaryDirectory() as tmp:
        lib = Path(tmp) / "codegraph-java.d"
        lib.mkdir()
        compile_analyzer(args.cache, lib)
        for host in hosts if args.matrix else [current]:
            manifest = build(host, lib, args.bin / host if args.matrix else args.bin, args.out,
                             json.loads(args.registry.read_text()) if args.registry else None)
            if args.registry:
                subprocess.run(["go", "run", "./tools/build", "-cli-only", "-registry", manifest,
                                "-bin", args.bin], check=True)
