"""Verify source identities on a clean mybatis-3.5.19 checkout, with no third-party jars."""
import argparse
from collections import Counter
import json
from pathlib import Path
import subprocess
import tempfile

BASE = "src/main/java/org/apache/ibatis/"
SESSION = BASE + "session/defaults/DefaultSqlSession.java"
EXECUTOR = BASE + "executor/Executor.java"
# Zero-based identifier positions. The two query overloads share a name and receiver.
CALLS = {
    (124, 34): ("selectCursor", EXECUTOR, "queryCursor", 44, 16),
    (146, 11): ("selectList", SESSION, "selectList", 149, 22),
    (151, 41): ("selectList", BASE + "session/Configuration.java", "getMappedStatement", 914, 25),
    (152, 18): ("selectList", BASE + "mapping/MappedStatement.java", "isDirtySelect", 302, 17),
    (153, 22): ("selectList", EXECUTOR, "query", 41, 14),
    (153, 32): ("selectList", SESSION, "wrapCollection", 318, 17),
    (196, 22): ("update", EXECUTOR, "update", 36, 6),
}


def verify(graph, full, expected):
    objects = graph["objects"]
    found = set()
    implementations = set()
    for r in graph["relations"]:
        source, target = objects[r["sourceId"]], objects[r["targetId"]]
        site = r.get("site")
        if not full and site and site["file"] != SESSION:
            raise ValueError(f"Unexpected expansion: {site}")
        if r["kind"] == "structural" and r["semantic"] == "code.implements" and source["name"] == "query":
            for d in source["declarations"]:
                if d["file"] == BASE + "executor/BaseExecutor.java":
                    dest, = target["declarations"]
                    if dest["file"] != EXECUTOR or target["name"] != "query":
                        raise ValueError(target)
                    implementations.add((d["start"][0], dest["start"][0]))
        if r["kind"] != "call" or site["file"] != SESSION:
            continue
        key = tuple(site["start"])
        if key not in CALLS:
            continue
        caller, file, name, line, column = CALLS[key]
        decl, = target["declarations"]
        if (key in found or source["name"] != caller or target["name"] != name or
                decl["file"] != file or decl["start"] != [line, column] or
                target.get("extensions", {}).get("code.declaration_only", False) != (not full and file != SESSION)):
            raise ValueError(f"Incorrect target at {key}: {target}")
        if file == EXECUTOR and objects[r["receiverId"]]["name"] != "executor":
            raise ValueError(f"Wrong receiver at {key}")
        found.add(key)
    if found != set(CALLS):
        raise ValueError(f"Missing calls: {set(CALLS) - found}")
    paths = {d["file"] for o in objects.values() for d in o["declarations"]}
    if full and (paths != expected or implementations != {(132, 41), (141, 38)}):
        raise ValueError(f"Files changed: {paths ^ expected}, implementations: {implementations}")
    if not any(i.get("coverage") == "partial" and i["reason"] == "missing_context" for i in graph["issues"]):
        raise ValueError("Missing dependencies were not reported")
    print("MyBatis 3.5.19", "full" if full else "selection", len(found), "calls,", len(paths), "files,",
          len(objects), "objects,", len(graph["relations"]), "edges,", dict(Counter(i["reason"] for i in graph["issues"])))


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("root", type=Path)
    ap.add_argument("--cli", type=Path, default=Path("bin/codegraph"))
    ap.add_argument("--full", action="store_true")
    args = ap.parse_args()
    paths = {p.relative_to(args.root).as_posix() for p in (args.root / "src/main/java").rglob("*.java")}
    if len(paths) != 386:
        raise ValueError("Use an unmodified MyBatis 3.5.19 source tree")
    with tempfile.TemporaryDirectory() as tmp:
        repo = Path(tmp).resolve()
        config = repo / "codegraph.json"
        config.write_text(json.dumps({"projects": [{"root": ".", "projectFile": "pom.xml",
                                                    "environment": {"localRepository": str(repo)}}]}))
        command = [args.cli.resolve(), "build", args.root, "--offline", "--config", config]
        for full in ([False, True] if args.full else [False]):
            result = subprocess.check_output(command + ([] if full else ["--file", SESSION]))
            verify(json.loads(result), full, paths)
