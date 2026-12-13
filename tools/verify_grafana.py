"""Check six source bindings in Grafana v12.0.0, including two cross-file calls."""
import argparse
from collections import Counter
import json
from pathlib import Path
import subprocess
import tempfile


PACKAGE = "packages/grafana-data"
TEXT = PACKAGE + "/src/text/"
# Source file, UTF-16 call site, caller -> definition file, name, UTF-16 name/arrow.
CALLS = {
    ("markdown.ts", 44, 9): ("renderMarkdown", "sanitize.ts", "sanitizeTextPanelContent", 82, 16),
    ("markdown.ts", 66, 9): ("renderTextPanelMarkdown", "sanitize.ts", "sanitizeTextPanelContent", 82, 16),
    ("string.ts", 32, 7): ("stringToJsRegex", "string.ts", "stringStartsAsRegEx", 23, 16),
    ("text.ts", 21, 21): ("findHighlightChunksInText", "text.ts", "findMatchesInText", 34, 16),
    ("text.ts", 41, 29): ("findMatchesInText", "text.ts", "parseFlags", 72, 16),
    ("text.ts", 41, 40): ("findMatchesInText", "text.ts", None, 27, 45),
}


def verify(graph, full):
    objects = graph["objects"]
    found = set()
    selected = {TEXT + site[0] for site in CALLS}
    for edge in graph["relations"]:
        site = edge.get("site")
        if site and not full and site["file"] not in selected:
            raise ValueError(f"Unexpected expansion at {site}")
        if edge["kind"] != "call" or not site["file"].startswith(TEXT):
            continue
        key = (site["file"][len(TEXT):], *site["start"])
        if key not in CALLS:
            continue
        caller, file, name, line, col = CALLS[key]
        target = objects[edge["targetId"]]
        decl, = target["declarations"]
        if (key in found or objects[edge["sourceId"]]["name"] != caller or
                target["category"] != "callable" or target["name"] != name or
                decl["file"] != TEXT + file or decl["start"] != [line, col] or
                target.get("extensions", {}).get("code.declaration_only", False) !=
                (not full and TEXT + file not in selected)):
            raise ValueError(f"Unexpected binding at {key}: {target}")
        found.add(key)
    if missing := set(CALLS) - found:
        raise ValueError(f"Missing calls: {missing}")
    paths = {d["file"] for o in objects.values() for d in o["declarations"]}
    print("Grafana v12.0.0", "package" if full else "selection", len(found), "verified calls,",
          len(paths), "files with declarations,", len(objects), "objects,", len(graph["relations"]), "relations,",
          dict(Counter(i["reason"] for i in graph["issues"])))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("--cli", type=Path, default=Path("bin/codegraph"))
    parser.add_argument("--full", action="store_true", help="also analyze the entire grafana-data program")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as tmp:
        config = Path(tmp).resolve() / "config.json"
        config.write_text(json.dumps({"projects": [{"root": PACKAGE, "language": "typescript"}]}))
        command = [args.cli.resolve(), "build", args.root, "--offline", "--config", config]
        for full in ([False, True] if args.full else [False]):
            selection = [] if full else [arg for name in sorted({k[0] for k in CALLS})
                                         for arg in ("--file", TEXT + name)]
            verify(json.loads(subprocess.check_output(command + selection, timeout=240)), full)
