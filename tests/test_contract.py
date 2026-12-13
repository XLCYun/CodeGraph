"""Validate the interface draft and its examples without starting an analyzer."""

import json
import re
import unittest
from pathlib import Path

from jsonschema import Draft202012Validator


ROOT = Path(__file__).resolve().parents[1]


def unique_keys(pairs):
    obj = dict(pairs)
    if len(obj) != len(pairs):
        raise ValueError("duplicate JSON key")
    return obj


def read(path):
    return json.loads((ROOT / path).read_text(encoding="utf-8"), object_pairs_hook=unique_keys)


class ContractTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.validators = {}
        for path in (ROOT / "schema").glob("*.schema.json"):
            schema = read(path)
            Draft202012Validator.check_schema(schema)
            cls.validators[schema["title"]] = Draft202012Validator(schema)
        cls.graph = read("examples/graph.json")

    def test_examples(self):
        cases = {
            "BuildRequest": "build-request",
            "Configuration": "codegraph",
            "CodeGraph": "graph",
            "BuildError": "build-error",
        }
        self.assertEqual(set(self.validators), set(cases))
        for title, name in cases.items():
            self.validators[title].validate(read(f"examples/{name}.json"))
        self.validators["BuildRequest"].validate({"projectRoot": ".", "configPath": "ci.json"})
        self.validators["BuildRequest"].validate(read("examples/build-request-files.json"))
        self.validators["Configuration"].validate({})
        self.validators["Configuration"].validate({"projects": [{"root": "."}]})
        readme = (ROOT / "README.md").read_text(encoding="utf-8")
        for snippet in re.findall(r"```json\n(.*?)```", readme, re.S):
            self.assertIn(json.loads(snippet), self.graph["relations"])
        self.assertFalse(self.validators["BuildError"].is_valid(self.graph))
        self.assertFalse(self.validators["CodeGraph"].is_valid(read("examples/build-error.json")))

    def test_request_and_configuration_errors(self):
        for files in (None, [], "run.go", [None], [""], ["../run.go"], ["/app/run.go"],
                      ["run.go", "app/../save.go"], ["C:/app/run.go"], ["app\\run.go"]):
            with self.subTest(files=files):
                self.assertFalse(self.validators["BuildRequest"].is_valid({"projectRoot": ".", "files": files}))
        for request in ({}, {"projectRoot": "  "}, {"projectRoot": ".", "configPath": None}):
            self.assertFalse(self.validators["BuildRequest"].is_valid(request))
        for config in (
            {"version": 2}, {"projects": []}, {"projects": [{}]},
            {"projects": [{"root": ".."}]}, {"projects": [{"root": "/tmp"}]},
            {"projects": [{"root": ".", "projectFile": "../pom.xml"}]},
            {"projects": [{"root": ".", "environment": {"jdkHome": 17}}]},
            {"projects": [{"root": "."}, {"root": "."}]},
        ):
            with self.subTest(config=config):
                self.assertFalse(self.validators["Configuration"].is_valid(config))

    def test_graph_invariants(self):
        for path in ("examples/graph.json", "examples/partial-graph.json",
                     "proposals/01-object-relation/graph.json"):
            graph = read(path)
            self.validators["CodeGraph"].validate(graph)
            objects = graph["objects"]
            for key in objects:
                seen = set()
                while key is not None:
                    self.assertNotIn(key, seen)
                    seen.add(key)
                    key = objects[key].get("parentId")
            edges = graph["relations"]
            self.assertEqual(len(edges), len({json.dumps(e, sort_keys=True) for e in edges}))
            for item in edges + graph["issues"]:
                for field in ("sourceId", "targetId", "receiverId"):
                    if field in item:
                        self.assertIn(item[field], objects)
                if item.get("semantic") == "code.has_type":
                    self.assertEqual(objects[item["sourceId"]]["category"], "value")
                    self.assertEqual(objects[item["targetId"]]["category"], "type")

    def test_parameter_types_receivers_and_implementations(self):
        objects, edges = self.graph["objects"], self.graph["relations"]
        self.assertEqual(objects["s"]["kind"], "parameter")
        self.assertEqual(objects["local"]["kind"], "local_variable")
        for key in ("s", "local"):
            self.assertEqual(objects[key]["parentId"], "run")
        types = [(e["sourceId"], e["kind"], e["targetId"]) for e in edges
                 if e.get("semantic") == "code.has_type"]
        self.assertCountEqual(types, [("s", "reference", "store"),
                                      ("local", "structural", "store"),
                                      ("d", "structural", "disk")])
        implementations = {e["sourceId"] for e in edges
                           if e["targetId"] == "store" and e.get("semantic") == "code.implements"}
        self.assertEqual(implementations, {"disk", "memory"})
        calls = [(e["sourceId"], e.get("receiverId"), e["targetId"])
                 for e in edges if e["kind"] == "call"]
        self.assertCountEqual(calls, [("run", "s", "storeSave"), ("run", "local", "storeSave"),
                                      ("start", "d", "diskSave"), ("start", None, "run"),
                                      ("start", None, "run")])

    def test_ranges_match_source(self):
        doc = (ROOT / "examples/cross-file.md").read_text(encoding="utf-8")
        files = dict(re.findall(r"`([^\n`]+\.go)`\n\n```go\n(.*?)```", doc, re.S))

        def token(span):
            lines = files[span["file"]].splitlines()
            (row, start), (last, end) = span["start"], span["end"]
            self.assertEqual(row, last)  # All names in this fixture are single-line.
            raw = lines[row].encode("utf-16-le")
            self.assertLessEqual(end * 2, len(raw))
            if "extent" in span:
                full = span["extent"]
                self.assertLessEqual(full["start"], span["start"])
                self.assertLessEqual(span["end"], full["end"])
                for line, column in full.values():
                    self.assertLessEqual(2 * column, len(lines[line].encode("utf-16-le")))
            return raw[2 * start:2 * end].decode("utf-16-le")

        objects = self.graph["objects"]
        for obj in objects.values():
            for decl in obj["declarations"]:
                self.assertEqual(token(decl), obj["name"])
        for edge in self.graph["relations"]:
            if "site" in edge:
                self.assertEqual(token(edge["site"]), objects[edge["targetId"]]["name"])
        self.assertEqual(token(self.graph["issues"][0]["site"]), "Missing")

    def test_invalid_graph_shapes(self):
        obj = self.graph["objects"]["s"]
        edge = next(e for e in self.graph["relations"] if e["sourceId"] == "s")
        issue = self.graph["issues"][0]["site"]
        partial = read("examples/partial-graph.json")["issues"][0]
        for change in (
            {"objects": {"s": {**obj, "category": "type"}}},
            {"objects": {"s": {k: v for k, v in obj.items() if k != "parentId"}}},
            {"relations": [{**edge, "kind": "structural"}]},
            {"relations": [{**edge, "kind": "call"}]},
            {"relations": [{**edge, "receiverId": "s"}]},
            {"relations": [{**edge, "confidence": 0.9}]},
            {"relations": [{**edge, "site": {**issue, "extent": issue}}]},
            {"issues": [{**self.graph["issues"][0], "targetId": "storeSave"}]},
            {"issues": [{**partial, "coverage": "complete"}]},
            {"issues": [{"reason": "missing_context", "message": "where?"}]},
        ):
            with self.subTest(change=change):
                self.assertFalse(self.validators["CodeGraph"].is_valid({**self.graph, **change}))


if __name__ == "__main__":
    unittest.main()
