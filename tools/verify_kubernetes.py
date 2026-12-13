"""Verify the delivered CLI graph against the pinned Kubernetes v1.32.0 checks.

Run with uv run --with ijson python tools/verify_kubernetes.py <graph.json>.
Only the selected declarations, package paths and counters stay in memory.
"""
import argparse
import hashlib
import json
from collections import Counter, defaultdict
from pathlib import Path

import ijson

BASELINE = Path(__file__).resolve().parents[1] / "proposals/go-analyzer/kubernetes.calls.json"
FILES_SHA256 = "2d33997475ff07c0013a34f816f5de6a98666d3f83e0e3c45a85e9b8c6db39cf"
FOO = "staging/src/k8s.io/sample-controller/pkg/generated/listers/samplecontroller/v1alpha1/foo.go"


def span(location):
    return location["file"], tuple(location["start"]), tuple(location["end"])


def verify(path):
    calls = json.loads(BASELINE.read_text())["calls"]
    expected = {span(c["site"]): (c["name"], span(c["declaration"])) for c in calls}
    if len(expected) != 15:
        raise ValueError("expected 15 distinct call sites")
    wanted = set(expected.values())
    declarations = defaultdict(list)
    paths, packages, objects = set(), 0, 0
    types = defaultdict(list)
    with path.open("rb") as stream:
        for oid, obj in ijson.kvitems(stream, "objects"):
            objects += 1
            if obj["kind"] == "package" and obj["declarations"]:
                packages += 1
                paths.update(d["file"] for d in obj["declarations"])
            for d in obj["declarations"]:
                if d["file"] == FOO and obj["category"] == "type":
                    types[obj["name"]].append(oid)
                key = obj["name"], span(d)
                if key in wanted:
                    declarations[key].append(oid)

    digest = hashlib.sha256("".join(p + "\n" for p in sorted(paths)).encode()).hexdigest()
    if (packages, len(paths), digest) != (2464, 8017, FILES_SHA256):
        raise ValueError(f"package declarations differ from the baseline: {packages} {len(paths)} {digest}")
    value, = types["fooLister"]
    interface, = types["FooLister"]
    hits, pointers, implementations = defaultdict(list), [], Counter()
    kinds = Counter()
    with path.open("rb") as stream:
        for edge in ijson.items(stream, "relations.item"):
            kinds[edge["kind"]] += 1
            if edge["kind"] == "call":
                site = span(edge["site"])
                if site in expected:
                    hits[site].append(edge["targetId"])
            if edge.get("semantic") == "go.element_type" and edge["targetId"] == value:
                pointers.append(edge["sourceId"])
            if edge.get("semantic") == "code.implements" and edge["targetId"] == interface:
                implementations[edge["sourceId"]] += 1

    for site, target in expected.items():
        if len(hits[site]) != 1 or hits[site] != declarations[target]:
            raise ValueError(f"{site} expected {target}, got IDs {hits[site]}")
    pointer, = pointers
    if implementations[pointer] != 1 or implementations[value] != 0:
        raise ValueError("expected *fooLister to implement FooLister, but not fooLister")
    with path.open("rb") as stream:
        issues = Counter(issue["reason"] for issue in ijson.items(stream, "issues.item"))
    if set(issues) - {"dynamic"}:
        raise ValueError(f"unexpected analysis gaps: {issues}")
    print(json.dumps(dict(packages=packages, files=len(paths), pathsSHA256=digest,
                          objects=objects, relations=sum(kinds.values()), kinds=kinds, issues=issues,
                          checkedCalls=len(expected), pointerImplements=implementations[pointer],
                          valueImplements=implementations[value], bytes=path.stat().st_size), indent=2))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("graph", type=Path)
    verify(parser.parse_args().graph)
