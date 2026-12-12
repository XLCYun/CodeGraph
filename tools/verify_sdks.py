"""Run a single CLI/analyzer pair against explicitly supplied Go executables."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile


def check(cli, go):
    env = dict(os.environ, PATH=str(go.parent) + os.pathsep + os.environ["PATH"],
               GOWORK="off", GOENV="off", GOTOOLCHAIN="local", GOPROXY="off",
               GOSUMDB="off", GOFLAGS="", CGO_ENABLED="0")
    for key in ("GOOS", "GOARCH", "GOROOT"):
        env.pop(key, None)
    info = json.loads(subprocess.check_output(
        [go, "env", "-json", "GOVERSION", "GOROOT", "GOOS", "GOARCH"], env=env))
    version = info["GOVERSION"]
    minor = int(version.split(".")[1])

    with tempfile.TemporaryDirectory() as temp:
        root = Path(temp)
        for module in ("app", "lib"):
            (root / module).mkdir()
        (root / "codegraph.json").write_text(json.dumps({"projects": [{
            "root": ".", "language": "go", "projectFile": "go.work",
            "environment": {"goRoot": info["GOROOT"]}}]}))
        def build(level, loop=False):
            directive = f"go 1.{level}\n"
            (root / "go.work").write_text(directive + "use (\n ./app\n ./lib\n)\n")
            for m in ("app", "lib"):
                (root / m / "go.mod").write_text(f"module example.org/{m}\n{directive}")
            (root / "lib/lib.go").write_text(
                "package lib\nfunc Keep[T any](x T) T { return x }\n"
                + ("type Values[T any] = []T\n" if level >= 24 else ""))
            (root / "app/run.go").write_text(
                'package app\nimport "example.org/lib"\nimport "strings"\n'
                'func Run(s string) string { return lib.Keep(strings.TrimSpace(s)) }\n'
                + ("func Count() { for range 2 {} }\n" if loop else ""))
            before = {p: p.read_bytes() for p in root.rglob("*") if p.is_file()}
            proc = subprocess.run([cli, "build", root, "--offline"], env=env,
                                  capture_output=True, timeout=120)
            if proc.returncode or proc.stderr:
                raise ValueError(proc.stderr.decode())
            if before != {p: p.read_bytes() for p in root.rglob("*") if p.is_file()}:
                raise ValueError("project changed")
            return json.loads(proc.stdout)

        levels = range(18, minor + 1)
        for level in levels:
            graph = build(level, loop=level >= 22)
            if graph["issues"]:
                raise ValueError(f"go 1.{level}: {graph['issues'][:2]}")
            if level >= 24 and not any(o["name"] == "Values" and o["kind"] == "type_alias"
                                      for o in graph["objects"].values()):
                raise ValueError("missing generic alias")
            calls = [graph["objects"][r["targetId"]] for r in graph["relations"] if r["kind"] == "call"]
            if sorted(o["name"] for o in calls) != ["Keep", "TrimSpace"]:
                raise ValueError(f"go 1.{level}: unexpected targets")
            for obj in calls:
                if obj["name"] == "Keep" and obj["declarations"][0]["file"] != "lib/lib.go":
                    raise ValueError("generic call did not bind to the project declaration")
                if obj["name"] == "TrimSpace" and obj.get("origin") != "external":
                    raise ValueError("standard library call did not bind")
        if minor >= 22:
            invalid = build(21, loop=True)
            if not any(i.get("coverage") == "partial" for i in invalid["issues"]):
                raise ValueError("accepted range over integer under go 1.21")
    return {"sdk": version, "platform": info["GOOS"] + "/" + info["GOARCH"],
            "directives": [f"1.{v}" for v in levels], "checkedRangeGate": minor >= 22}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cli", type=Path)
    parser.add_argument("go", nargs="+", type=Path)
    parser.add_argument("--report", type=Path)
    args = parser.parse_args()
    cli = args.cli.resolve(strict=True)
    tests = []
    failed = False
    for go in args.go:
        try:
            row = check(cli, go.resolve(strict=True))
            tests.append(row)
            print(row, flush=True)
        except (ValueError, OSError, subprocess.SubprocessError) as error:
            print(f"{go}: {error}", flush=True)
            failed = True
    if failed:
        raise SystemExit(1)
    if args.report:
        analyzer = cli.with_name("codegraph-go" + cli.suffix)
        report = {"binarySha256": hashlib.sha256(analyzer.read_bytes()).hexdigest(), "checks": tests}
        args.report.write_text(json.dumps(report, indent=2) + "\n")


if __name__ == "__main__":
    main()
