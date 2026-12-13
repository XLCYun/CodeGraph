#!/usr/bin/env python3
"""Independent protocol fixture. This executable only sees stdin and project files."""
import json
from pathlib import Path
import sys

req = json.load(sys.stdin)
assert req["protocol"] == 1
root = Path(req["projectRoot"])


def fail():
    print(json.dumps({"code": "analysis_failed", "message": f"{root}: secret-value"}), file=sys.stderr)
    sys.exit(1)


if req.get("operation") == "plan":
    jobs = []
    protocol = 1
    for i, project in enumerate(req["projects"]):
        assert project["language"] == "sample" and project["projectFile"] == "sample.project"
        directory = project["root"]
        marker = (root / directory / "sample.project").read_text()
        if marker == "no-plan":
            fail()
        job = {"projectIndex": i}
        if marker == "oversized":
            sys.stdout.write(" " * (17 << 20))
        if marker == "decimal":
            protocol, job["projectIndex"] = 1.0, float(i)
        if "files" in req:
            files = [f for f in req["files"] if str(Path(f).parent) == directory]
            if not files:
                continue
            job["files"] = files
        if marker == "extra":
            job["files"] = ["outside.sample"]
        if marker == "full":
            job.pop("files", None)
        if marker == "bad-index":
            job["projectIndex"] = 1000
        if marker == "duplicate":
            jobs.append(job)
        jobs.append(job)
    print(json.dumps({"protocol": protocol, "jobs": jobs}))
    sys.exit()

project = req["project"]
assert project["language"] == "sample"
directory = Path(project["root"])
mode = (root / directory / "sample.project").read_text()
if mode == "fail":
    fail()
if mode == "bad-graph":
    print("{}")
    sys.exit()
if mode in ("empty", "no-coverage"):
    issues = []
    if mode == "no-coverage":
        scope = {k: project[k] for k in ("root", "language", "projectFile")}
        issues.append({"project": scope, "stage": "analysis", "coverage": "none",
                       "reason": "missing_context", "message": "Missing project context."})
    print(json.dumps({"objects": {}, "relations": [], "issues": issues}))
    sys.exit()
file = (directory / "run.sample").as_posix()
assert "files" not in req or req["files"] == [file]
assert (root / file).read_text() == "Main s.Save()"
def site(start, end):
    return {"file": file, "start": [0, start], "end": [0, end]}

def symbol(name, kind, category, start):
    return {"name": name, "language": "sample", "category": category,
            "kind": kind, "declarations": [site(start, start + len(name))]}

message = "Fixture diagnostic."
if mode == "private-message":
    message = f"{root} {project['callerEnvironment']['TMPDIR']} secret-value"

print(json.dumps({
    "objects": {"1": symbol("Main", "function", "callable", 0),
                "2": dict(symbol("s", "parameter", "value", 5), parentId="1"),
                "3": {"language": "sample", "category": "callable", "name": "Save",
                      "kind": "method", "origin": "external", "declarations": []}},
    "relations": [{"kind": "call", "sourceId": "1", "targetId": "3", "receiverId": "2",
                   "site": site(7, 11)}],
    "issues": [{"sourceId": "1", "kind": "reference", "site": site(5, 6),
                "reason": "unresolved", "message": message}]}))
