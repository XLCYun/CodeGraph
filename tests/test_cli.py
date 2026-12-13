"""Exercise real CLI processes using the public v1 contracts and reference graph."""
import json
import os
import re
import shutil
import subprocess
import tempfile
import unittest
from unittest.mock import patch
from pathlib import Path

from jsonschema import Draft202012Validator

from test_contract import ROOT, read, unique_keys

EXE = ".exe" if os.name == "nt" else ""


class CLITest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        if "CODEGRAPH_BIN" not in os.environ:
            subprocess.run(["go", "run", "./tools/build"], cwd=ROOT, check=True,
                           stdout=subprocess.DEVNULL)
        cls.bin = Path(os.environ.get("CODEGRAPH_BIN", ROOT / "bin")).resolve()
        cls.cli = cls.bin / ("codegraph" + EXE)
        cls.errors = Draft202012Validator(read("schema/build-error.schema.json"))
        cls.graphs = Draft202012Validator(read("schema/codegraph.schema.json"))

    def setUp(self):
        sandbox = tempfile.TemporaryDirectory()
        self.addCleanup(sandbox.cleanup)
        self.root = Path(sandbox.name).resolve()

    def call(self, *args, status=0):
        p = subprocess.run([self.cli, *args], cwd=self.root, capture_output=True,
                           text=True, timeout=40)
        self.assertEqual(p.returncode, status, p.stderr or p.stdout)
        self.assertFalse(p.stdout if status else p.stderr)
        data = json.loads(p.stderr if status else p.stdout, object_pairs_hook=unique_keys)
        (self.errors if status else self.graphs).validate(data)
        return data

    def test_missing_root(self):
        result = self.call("build", status=2)
        self.assertEqual(result["code"], "invalid_request")

    def test_timeout_and_cleanup(self):
        expected = self.sample(fixed=True)
        scratch = self.root / "scratch"
        scratch.mkdir()
        with patch.dict(os.environ, {k: str(scratch) for k in ("TMPDIR", "TEMP", "TMP")}):
            for args in [("--timeout",), ("--timeout=0"), ("--timeout", "-1s"),
                         ("--timeout=1"), ("--timeout=2s", "--timeout=3s")]:
                self.assertEqual(self.call("build", ".", *args, status=2)["code"], "invalid_request")
            self.assertEqual(self.call("build", ".", "--timeout=1ns", status=1)["code"], "analysis_failed")
            self.assertGraph(self.call("build", ".", "--offline", "--timeout", "1m"), expected)
            self.assertEqual(list(scratch.glob("codegraph-*")), [])

    def test_config_relative_to_project(self):
        app = self.root / "app"
        app.mkdir()
        (app / "go.mod").write_text("module example.org/demo\n\ngo 1.23.0\n")
        for data in [None, {"version": 42}, {"projects": [{"root": "../oops"}]}]:
            if data:
                (app / "custom.json").write_text(json.dumps(data))
            e = self.call("build", "app", "--config", "custom.json", status=2)
            self.assertEqual(e["code"], "invalid_configuration")
            self.assertNotIn(str(self.root), e["message"])

    def sample(self, fixed=False, where="."):
        project = self.root / where
        project.mkdir(exist_ok=True)
        doc = (ROOT / "examples/cross-file.md").read_text()
        files = dict(re.findall(r"`([^\n`]+\.go)`\n\n```go\n(.*?)```", doc, re.S))
        files["go.mod"] = re.search(r"```go\.mod\n(.*?)```", doc, re.S)[1]
        expected = read("examples/graph.json")
        if fixed:
            files["run.go"] = files["run.go"].replace("d.Missing()", "d.Save()")
            expected["issues"].clear()
            expected["relations"].append(json.loads(re.search(r"```json\n(.*?)```", doc, re.S)[1]))
        for file, content in files.items():
            (project / file).write_text(content)
        return expected

    def assertGraph(self, actual, expected):
        # Object IDs are opaque. Match declaration spans before comparing edges.
        def key(obj):
            return (obj["language"], obj["kind"], tuple(sorted(
                (d["file"], tuple(d["start"]), tuple(d["end"])) for d in obj["declarations"])))

        index = {key(v): k for k, v in expected["objects"].items()}
        mapping = {k: index[key(v)] for k, v in actual["objects"].items()}
        self.assertCountEqual(mapping.values(), expected["objects"].keys())
        for k, obj in actual["objects"].items():
            reference = expected["objects"][mapping[k]]
            self.assertEqual(obj["name"], reference["name"])
            self.assertEqual(obj["category"], reference["category"])
            self.assertEqual(mapping[obj["parentId"]] if "parentId" in obj else None,
                             reference.get("parentId"))
            if "extensions" in reference:
                self.assertEqual(obj.get("extensions"), reference["extensions"])
            for d in reference["declarations"]:
                self.assertTrue(any(d.items() <= a.items() for a in obj["declarations"]))
        for item in actual["relations"] + actual["issues"]:
            for field in ("sourceId", "targetId", "receiverId"):
                if field in item:
                    item[field] = mapping[item[field]]
        self.assertCountEqual(actual["relations"], expected["relations"])
        for graph in [actual, expected]:
            for issue in graph["issues"]:
                self.assertTrue(issue.pop("message").strip())
        self.assertCountEqual(actual["issues"], expected["issues"])

    def test_four_files(self):
        expected = self.sample(fixed=True)
        before = {p: p.read_bytes() for p in self.root.iterdir()}
        self.assertGraph(self.call("build", ".", "--offline"), expected)
        self.assertEqual(before, {p: p.read_bytes() for p in self.root.iterdir()})

    def test_conflicting_declarations_never_pick_a_recovered_target(self):
        self.module("package demo\nfunc Run() { Save(); Good() }\nfunc Good() {}\n")
        (self.root / "save.go").write_text("package demo\nfunc Save() {}\n")
        for name in ("a.go", "z.go"):
            extra = self.root / name
            extra.write_text("package demo\nfunc Save() {}\n")
            for selection in (("--file", "run.go"), ()):
                with self.subTest(name=name, files=selection):
                    graph = self.call("build", ".", "--offline", *selection)
                    self.assertEqual([graph["objects"][r["targetId"]]["name"]
                                      for r in graph["relations"] if r["kind"] == "call"], ["Good"])
                    issues = [i for i in graph["issues"] if i.get("kind") == "call"]
                    self.assertEqual([(i["reason"], i["site"]) for i in issues], [
                        ("ambiguous", {"file": "run.go", "start": [1, 13], "end": [1, 17]})])
            extra.unlink()

    def test_conflicting_members_are_scoped_to_their_receiver_and_package(self):
        self.module('package demo\nimport "example.org/demo/db"\n'
                    'func Run(a db.A, b db.B) { a.Save(); b.Save(); db.Open(); _ = db.Count }\n')
        db = self.root / "db"
        db.mkdir()
        (db / "one.go").write_text(
            "package db\ntype A struct{}\ntype B struct{}\nfunc (A) Save() {}\n"
            "func (B) Save() {}\nfunc Open() {}\nvar Count int\n")
        (db / "two.go").write_text("package db\nfunc (*A) Save() {}\nfunc Open() {}\nvar Count int\n")
        for scope in ((), ("--file", "run.go")):
            graph = self.call("build", ".", "--offline", *scope)
            objects = graph["objects"]
            calls = [objects[r["targetId"]] for r in graph["relations"] if r["kind"] == "call"]
            self.assertEqual([(objects[c["parentId"]]["name"], c["name"]) for c in calls], [("B", "Save")])
            self.assertCountEqual([i["kind"] for i in graph["issues"] if i["reason"] == "ambiguous"
                                   and i["site"]["file"] == "run.go"], ["call", "call", "reference"])

    def test_conflicting_parameters_and_locals_do_not_poison_other_scopes(self):
        self.module("""package demo
func Bad(x int, x string) { _ = x }
func Local() { var x int; var x string; _ = x }
func Good(x int) { _ = x }
""")
        g = self.call("build", ".", "--offline")
        self.assertEqual([r["site"]["start"][0] for r in g["relations"]
                          if r.get("semantic") == "code.reads"], [3])
        self.assertCountEqual([i["site"]["start"][0] for i in g["issues"]
                               if i["reason"] == "ambiguous"], [1, 2])

    def test_duplicate_fields_and_interface_methods_do_not_bind(self):
        self.module("""package demo
func Run(a Row, b Store, c Other) {
    _ = a.X
    a.X = 2
    b.Save()
    _ = c.Read
}
""")
        (self.root / "model.go").write_text("""package demo
type Row struct { X int; X string }
type Store interface { Save(); Save(int) }
type Other struct { Read int }
func (Other) Read() {}
""")
        for scope in ((), ("--file", "run.go")):
            g = self.call("build", ".", "--offline", *scope)
            self.assertFalse([r for r in g["relations"] if g["objects"][r["targetId"]]["name"]
                              in ("X", "Read", "Save")])
            self.assertCountEqual([(i["kind"], i["site"]["start"][0]) for i in g["issues"]
                                   if i["reason"] == "ambiguous" and i["site"]["file"] == "run.go"],
                                  [("reference", 2), ("reference", 3), ("call", 4), ("reference", 5)])

    def test_receiver_conflicts_invalidate_only_dependent_bindings(self):
        self.module("""package demo
func Run(d Disk, e Envelope, ok A, other Other) {
    x.Foo()
    Get().Foo()
    _ = x.F
    x.F = 4
    d.Foo()
    e.Foo()
    var _ I = e
    y := x
    y.Foo()
    _ = other.F
    _ = ok.F
    ok.Foo()
}
""")
        (self.root / "a.go").write_text("""package demo
type I interface{ Foo() }
type A struct{ F int }
func(A) Foo(){}
type Other A
func(Other) F(){}
type Disk struct{ A }
type Envelope struct{ Disk }
var x A
func Get() A { return A{} }
""")
        (self.root / "b.go").write_text("""package demo
type B struct{ F string }
func(B) Foo(){}
type Disk struct{ B }
var x B
func Get() B { return B{} }
""")
        for scope in ((), ("--file", "run.go")):
            g = self.call("build", ".", "--offline", *scope)
            self.assertFalse([r for r in g["relations"] if r.get("semantic") == "code.implements"])
            members = [r for r in g["relations"] if r.get("site", {}).get("file") == "run.go"
                       and g["objects"][r["targetId"]]["name"] in ("Foo", "F")]
            self.assertCountEqual([(r["kind"], r["site"]["start"][0]) for r in members],
                                  [("reference", 12), ("call", 13)])
            self.assertCountEqual([i["site"]["start"][0] for i in g["issues"]
                                   if i.get("kind") == "call" and i["reason"] == "ambiguous"],
                                  [2, 3, 3, 6, 7, 10])

    def test_imported_inferred_types_match_full_and_selected_graphs(self):
        self.module("""package demo
import "example.org/demo/lib"
func Run() {
    lib.Current.Save()
    x := lib.Current
    x.Save()
    lib.Explicit.Save()
}
""")
        (self.root / "lib").mkdir()
        (self.root / "lib/model.go").write_text("""package lib
type Disk struct{}
type Mem struct{}
func (Disk) Save() {}
func (Mem) Save() {}
var v Disk
var v Mem
var Current = v
var Explicit Disk = v
""")
        for scope in ((), ("--file", "run.go")):
            with self.subTest(scope=scope):
                g = self.call("build", ".", "--offline", *scope)
                relations = g["relations"]
                self.assertEqual([r["site"]["start"][0] for r in relations if r["kind"] == "call"], [6])
                self.assertFalse([r for r in relations if r.get("semantic") == "code.has_type"
                                  and g["objects"][r["sourceId"]]["name"] in ("x", "Current")])
                self.assertCountEqual([r["site"]["start"][0] for r in relations
                                       if r.get("semantic") == "code.reads"
                                       and g["objects"][r["targetId"]]["name"] == "Current"], [3, 4])
                self.assertCountEqual([i["site"]["start"][0] for i in g["issues"]
                                       if i.get("kind") == "call" and i["reason"] == "ambiguous"], [3, 5])

    def test_implementation_requires_unambiguous_assignment_target(self):
        self.module("package demo\nfunc Run() { x = Disk{} }\n")
        (self.root / "model.go").write_text(
            "package demo\ntype Store interface{Save()}\ntype Disk struct{}\n"
            "func(Disk) Save(){}\nvar x Store\nvar x any\n")
        for scope in ((), ("--file", "run.go")):
            g = self.call("build", ".", "--offline", *scope)
            self.assertFalse([r for r in g["relations"] if r.get("semantic") == "code.implements"])
            self.assertIn("ambiguous", [i["reason"] for i in g["issues"]])

    def test_ambiguous_type_inference_does_not_invent_bindings(self):
        for model, body in [
            ("type C interface{ A; B }", "x := c.Get(); x.Save(); c.Get().Save(); var _ Store = c.Get()"),
            ("type C interface{ B; A }", "x := c.Get(); x.Save(); c.Get().Save(); var _ Store = c.Get()"),
            ("type C struct{}; var xs []Disk; var xs []Mem", "for _, x := range xs { x.Save() }"),
            ("type C struct{}; var v Disk; var v Mem", "x := Id(v); x.Save(); Id(v).Save()")
        ]:
            self.module("package demo\nfunc Run(c C) { " + body + " }\n")
            (self.root / "model.go").write_text("""package demo
type Store interface{ Save() }
type Disk struct{}
type Mem struct{}
func(Disk) Save(){}
func(Mem) Save(){}
type A interface { Get() Disk }
type B interface { Get() Mem }
func Id[T any](v T) T { return v }
""" + model + "\n")
            for scope in ((), ("--file", "run.go")):
                with self.subTest(model=model, scope=scope):
                    g = self.call("build", ".", "--offline", *scope)
                    ids = [k for k, o in g["objects"].items() if o["name"] == "x"]
                    self.assertEqual(len(ids), 1)
                    self.assertFalse([r for r in g["relations"] if (r["kind"] == "call"
                                      and g["objects"][r["targetId"]]["name"] != "Id")
                                      or r.get("semantic") == "code.implements"
                                      or (r.get("semantic") == "code.has_type" and r["sourceId"] in ids)])
                    self.assertIn("ambiguous", [i["reason"] for i in g["issues"]])

    def test_promoted_ambiguous_methods_cannot_prove_implementations(self):
        self.module("package demo\ntype Wrapped struct{ M }\n"
                    "func Run(w Wrapped) { w.Save(); var _ Target = w }\n")
        for conflicting in ("type A interface{ Save() }; type A interface{ Save(int) }; type M interface{ A }",
                            "type A interface{ Save() }; type B interface{ Save(int) }; type M interface{ A; B }"):
            (self.root / "model.go").write_text(
                "package demo\ntype Target interface{ Save() }\n" + conflicting + "\n")
            for scope in ((), ("--file", "run.go")):
                g = self.call("build", ".", "--offline", *scope)
                self.assertFalse([r for r in g["relations"] if r["kind"] == "call"
                                  or r.get("semantic") == "code.implements"])
                self.assertIn(("call", "ambiguous"), [(i.get("kind"), i["reason"]) for i in g["issues"]])

    def test_missing_embed_does_not_mask_a_conflict(self):
        self.module("package demo\nfunc Run(m M, a A) { m.Save(); a.Save() }\n")
        for embeds in ("Missing; A; B", "A; B; Missing"):
            (self.root / "model.go").write_text(
                "package demo\ntype A interface{ Save() }\ntype B interface{ Save(int) }\n"
                "type M interface{ " + embeds + " }\n")
            g = self.call("build", ".", "--offline", "--file", "run.go")
            self.assertEqual([g["objects"][r["receiverId"]]["name"] for r in g["relations"]
                              if r["kind"] == "call"], ["a"])
            self.assertIn("ambiguous", [i["reason"] for i in g["issues"]])
            self.assertIn("partial", [i.get("coverage") for i in g["issues"]])

    def test_incompatible_embedded_requirements_do_not_invalidate_the_original_interface(self):
        self.module("""package demo
func Run(a A, m M) {
    a.Save()
    m.Save()
    _ = m.Save
    var _ M = Disk{}
    var _ A = Disk{}
}
""")
        (self.root / "model.go").write_text("""package demo
type A interface { Save() }
type B interface { Save(int) }
type M interface { A; B }
type Disk struct{}
func (Disk) Save() {}
""")
        for scope in ((), ("--file", "run.go")):
            g = self.call("build", ".", "--offline", *scope)
            self.assertEqual([r["site"]["start"][0] for r in g["relations"] if r["kind"] == "call"], [2])
            self.assertCountEqual([i["kind"] for i in g["issues"] if i["reason"] == "ambiguous"],
                                  ["reference", "call"])
            targets = [g["objects"][r["targetId"]] for r in g["relations"]
                       if r.get("semantic") == "code.implements"]
            self.assertCountEqual([(o["name"], g["objects"][o["parentId"]]["name"]) for o in targets],
                                  [("A", "demo"), ("Save", "A")])
        self.module("package demo\nvar _ M = Disk{}\n")
        g = self.call("build", ".", "--offline", "--file", "run.go")
        self.assertFalse([r for r in g["relations"] if r.get("semantic") == "code.implements"])
        self.assertIn("partial", [i.get("coverage") for i in g["issues"]])

    def test_selected_file_keeps_only_direct_declarations(self):
        self.module("package demo\nfunc Run() { Save() }\n")
        (self.root / "save.go").write_text(
            "package demo\nfunc Save() { inner := 1; Next(inner) }\nfunc Ignored() { Unknown() }\n")
        (self.root / "caller.go").write_text("package demo\nfunc Caller() { Run() }\n")
        (self.root / "next.go").write_text("package demo\nfunc Next(n int) { Later() }\n")
        graph = self.call("build", ".", "--offline", "--file", "run.go")
        self.assertEqual(graph["issues"], [])
        self.assertCountEqual([o["name"] for o in graph["objects"].values()], ["demo", "Run", "Save"])
        call, = graph["relations"]
        target = graph["objects"][call["targetId"]]
        self.assertEqual((call["kind"], call["site"]["file"], target["name"]), ("call", "run.go", "Save"))
        self.assertEqual(target["declarations"], [{"file": "save.go", "start": [1, 5], "end": [1, 9]}])
        self.assertTrue(target["extensions"]["code.declaration_only"])
        graph = self.call("build", ".", "--file=run.go", "--file", "save.go", "--offline")
        names = {o["name"]: o for o in graph["objects"].values()}
        self.assertIn("inner", names)
        self.assertNotIn("Later", names)
        self.assertNotIn("code.declaration_only", names["Save"].get("extensions", {}))
        self.assertTrue(names["Next"]["extensions"]["code.declaration_only"])
        self.assertEqual([i["site"]["file"] for i in graph["issues"]], ["save.go"])
        self.assertCountEqual([graph["objects"][r["targetId"]]["name"]
                               for r in graph["relations"] if r["kind"] == "call"], ["Save", "Next"])

    def test_selected_workspace_file_binds_methods_and_fields(self):
        self.make_module("app", "example.org/app", """package app
import "example.org/db"
func Run(s db.Store, d *db.Disk) { local := s; local.Save(); d.Save(); _ = d.N }
""")
        self.make_module("db", "example.org/db", """package db
type Store interface { Save() }
type Underlying Disk
type Disk struct { N int }
func (*Disk) Save() { Next() }
func Next() {}
""")
        (self.root / "config").mkdir()
        (self.root / "config/go.work").write_text("go 1.23.0\nuse (\n ../app\n ../db\n)\n")
        args = ("build", ".", "--offline", "--file", "app/code.go")
        graph = self.call(*args)
        self.assertEqual(graph["issues"], [])
        objects = graph["objects"]
        by_name = {o["name"]: o for o in objects.values()}
        self.assertNotIn("Next", by_name)
        self.assertNotIn("Underlying", by_name)
        self.assertEqual(objects[by_name["N"]["parentId"]]["name"], "Disk")
        calls = []
        for edge in graph["relations"]:
            if "site" in edge:
                self.assertEqual(edge["site"]["file"], "app/code.go")
            if edge["kind"] == "call":
                target = objects[edge["targetId"]]
                self.assertTrue(target["extensions"]["code.declaration_only"])
                self.assertEqual(target["declarations"][0]["file"], "db/code.go")
                calls.append((objects[edge["receiverId"]]["name"], target["kind"],
                              objects[target["parentId"]]["name"], target["extensions"].get("go.receiver")))
        self.assertCountEqual(calls, [("local", "interface_method", "Store", None),
                                      ("d", "method", "Disk", "pointer")])
        for name in ("s", "local"):
            self.assertEqual([objects[r["targetId"]]["name"] for r in graph["relations"]
                              if r.get("semantic") == "code.has_type" and
                              objects[r["sourceId"]]["name"] == name], ["Store"])
        both = self.call(*args, "--file", "db/code.go")
        self.assertEqual(both["issues"], [])
        self.assertFalse(any(o.get("extensions", {}).get("code.declaration_only")
                             for o in both["objects"].values()))
        self.assertCountEqual([both["objects"][r["targetId"]]["name"]
                               for r in both["relations"] if r["kind"] == "call"], ["Save", "Save", "Next"])

    def test_dependency_used_only_in_skipped_body(self):
        self.module("package demo\nfunc Run() { Save() }\n")
        (self.root / "save.go").write_text(
            'package demo\nimport "example.org/missing"\nfunc Save() { missing.Store() }\n')
        args = ("build", ".", "--offline", "--file", "run.go")
        graph = self.call(*args)
        self.assertEqual(graph["issues"], [])
        self.assertEqual([graph["objects"][r["targetId"]]["name"] for r in graph["relations"]], ["Save"])
        both = self.call(*args, "--file=save.go")
        self.assertTrue(any(i.get("site", {}).get("file") == "save.go" and i["reason"] == "missing_context"
                            for i in both["issues"]))
        (self.root / "save.go").write_text(
            'package demo\nimport "example.org/missing"\nfunc Save() missing.Value { panic(0) }\n')
        self.assertTrue(any(i["reason"] == "missing_context" for i in self.call(*args)["issues"]))

    def test_selected_method_keeps_receiver_and_utf16_name_position(self):
        self.module("package demo\nfunc (d Disk) Run() { 保存() }\n")
        (self.root / "model.go").write_text(
            "package demo\ntype Disk struct { private int }\n//line virtual.go:1\n/*😀*/ func 保存() {}\n",
            encoding="utf-8")
        graph = self.call("build", ".", "--file", "run.go", "--offline")
        self.assertEqual(graph["issues"], [])
        names = {o["name"]: o for o in graph["objects"].values()}
        self.assertNotIn("private", names)
        self.assertEqual(graph["objects"][names["Run"]["parentId"]], names["Disk"])
        self.assertEqual(names["保存"]["declarations"], [{"file": "model.go", "start": [3, 12], "end": [3, 14]}])

    def test_selected_files_route_to_independent_modules(self):
        for name in ("one", "two", "unused"):
            self.make_module(name, "example.org/same", "package same\nfunc Run() { Save() }\nfunc Save() {}\n")
        (self.root / "unused/go.mod").write_text("module example.org/same\ngo 1.999.0\n")
        graph = self.call("build", ".", "--offline", "--file=one/code.go",
                          "--file", "./one/code.go", "--file", "two/code.go")
        self.assertEqual(graph["issues"], [])
        pairs = [(r["site"]["file"], graph["objects"][r["targetId"]]["declarations"][0]["file"])
                 for r in graph["relations"] if r["kind"] == "call"]
        self.assertCountEqual(pairs, [(f"{name}/code.go", f"{name}/code.go") for name in ("one", "two")])

    def test_invalid_file_selection_never_falls_back_to_full_build(self):
        app = self.make_module("app", "example.org/app", "package app\nfunc Run() {}\n")
        self.make_module("app/nested", "example.org/nested", "package nested\n")
        (self.root / "codegraph.json").write_text('{"projects":[{"root":"app"}]}')
        (app / "code_test.go").write_text("package app\n")
        (app / "ignored.go").write_text("//go:build never\n\npackage app\n")
        (app / "folder.go").mkdir()
        with tempfile.TemporaryDirectory() as outside:
            path = Path(outside) / "out.go"
            path.write_text("package app\n")
            (app / "link.go").symlink_to(path)
            for name in ("", "app/go.mod", "app/missing.go", str(app / "code.go"),
                         "app/../app/code.go", "app/code.go/", "app/code.go/.", "app//code.go",
                         "app/link.go", "app/folder.go", "app/ignored.go",
                         "app/code_test.go", "app/nested/code.go"):
                with self.subTest(name=name):
                    error = self.call("build", ".", "--offline", "--file", "app/code.go",
                                      "--file", name, status=2)
                    self.assertEqual(error["code"], "invalid_request")
                    self.assertNotIn(str(self.root), error["message"])

    def test_analyzer_rejects_empty_file_lists(self):
        self.module("package demo\nfunc Run() {}\n")
        for files in (None, [], [""]):
            request = {"protocol": 1, "projectRoot": str(self.root), "files": files,
                       "project": {"language": "go", "root": ".", "projectFile": "go.mod"}}
            proc = subprocess.run([self.bin / ("codegraph-go" + EXE)], input=json.dumps(request),
                                  text=True, capture_output=True, timeout=10)
            self.assertEqual(proc.returncode, 2)
            self.assertFalse(proc.stdout)
            self.assertEqual(json.loads(proc.stderr)["code"], "invalid_request")

    def test_partial_result_in_configured_subdirectory(self):
        expected = self.sample(where="lib")
        config = {"projects": [{"root": "lib", "language": "go", "projectFile": "go.mod"}]}
        (self.root / "custom.json").write_text(json.dumps(config))
        for obj in expected["objects"].values():
            for decl in obj["declarations"]:
                decl["file"] = "lib/" + decl["file"]
        for item in expected["relations"] + expected["issues"]:
            if "site" in item:
                item["site"]["file"] = "lib/" + item["site"]["file"]
        self.assertGraph(self.call("build", ".", "--config", "custom.json"), expected)

    def test_protocol(self):
        request = {"protocol": 2, "projectRoot": str(self.root),
                   "project": {"language": "go", "root": ".", "projectFile": "go.mod"}}
        proc = subprocess.run([self.bin / ("codegraph-go" + EXE)], input=json.dumps(request),
                              text=True, capture_output=True, timeout=10)
        self.assertEqual(proc.returncode, 2)
        self.assertFalse(proc.stdout)
        self.assertEqual(json.loads(proc.stderr)["code"], "invalid_request")

    def test_untrusted_executable_next_to_cli(self):
        self.sample()
        isolated = self.root / self.cli.name
        shutil.copy(self.cli, isolated)
        fake = self.root / ("codegraph-go" + EXE)
        fake.write_text("#!/bin/sh\necho ran > executed\n")
        fake.chmod(0o755)
        self.cli = isolated
        error = self.call("build", ".", "--offline", status=1)
        self.assertFalse((self.root / "executed").exists())
        self.assertEqual(error["code"], "analysis_failed")

    def module(self, source):
        (self.root / "go.mod").write_text("module example.org/demo\n\ngo 1.23.0\n")
        (self.root / "run.go").write_text(source, encoding="utf-8")

    def test_cross_package_alias_and_unicode(self):
        prefix = '\t_ = "😀汉"; right.'
        self.module('package demo\nimport left "example.org/demo/one"\n'
                    'import right "example.org/demo/two"\nfunc Run() {\n'
                    '\tleft.Save()\n//line renamed.go:88\n' + prefix + 'Save()\n}\n')
        for sub in ("one", "two"):
            folder = self.root / sub
            folder.mkdir()
            (folder / "save.go").write_text("package target\nfunc Save() {}\n")
        graph = self.call("build", ".", "--offline")
        self.assertEqual(graph["issues"], [])
        calls = [r for r in graph["relations"] if r["kind"] == "call"]
        result = [(r["site"]["file"], r["site"]["start"],
                   graph["objects"][r["targetId"]]["declarations"][0]["file"]) for r in calls]
        self.assertCountEqual(result, [("run.go", [4, 6], "one/save.go"),
                                      ("run.go", [6, len(prefix.encode("utf-16-le")) // 2],
                                       "two/save.go")])

    def test_dynamic_call_sites_use_the_function_value_name(self):
        self.module("""package demo
type Hooks struct { actions []func() }
func Factory() func() { return nil }
func Run(fs [][]func(), h Hooks, p *func()) {
    fs[0][1]()
    (h.actions[0])()
    (*p)()
    Factory()()
}
""")
        graph = self.call("build", ".", "--offline")
        self.assertEqual([(i["reason"], i["site"]["start"], i["site"]["end"]) for i in graph["issues"]],
                         [("dynamic", [4, 4], [4, 6]), ("dynamic", [5, 7], [5, 14]),
                          ("dynamic", [6, 6], [6, 7]), ("dynamic", [7, 13], [7, 14])])
        self.assertEqual([graph["objects"][r["targetId"]]["name"]
                          for r in graph["relations"] if r["kind"] == "call"], ["Factory"])

    def test_unnamed_call_and_non_callable_values(self):
        self.module("""package demo
func Run[T ~func()](fn T, n int, ns []int) {
    func(){}()
    fn()
    n()
    ns[0]()
}
""")
        graph = self.call("build", ".", "--offline")
        self.assertEqual([(r["site"]["start"], r["site"]["end"]) for r in graph["relations"]
                          if r["kind"] == "call"], [([2, 12], [2, 13])])
        self.assertCountEqual([(i["site"]["start"][0], i["reason"]) for i in graph["issues"]
                               if i.get("kind") == "call"],
                              [(3, "dynamic"), (4, "unresolved"), (5, "unresolved")])

    def test_selected_file_requires_valid_dependency_signatures(self):
        self.module("package demo\nfunc Run() { x := Save(); _ = x }\n")
        (self.root / "save.go").write_text("package demo\nfunc Save() Missing { panic(0) }\n")
        graph = self.call("build", ".", "--offline", "--file", "run.go")
        self.assertIn(("partial", "missing_context"),
                      [(i.get("coverage"), i["reason"]) for i in graph["issues"]])
        self.assertFalse([i for i in graph["issues"] if i.get("site", {}).get("file") == "save.go"])

    def test_dynamic_call_and_conversion(self):
        self.module("package demo\ntype Amount int\nfunc Save() {}\n"
                    "func Run() { _ = Amount(1); callback := Save; callback() }\n")
        graph = self.call("build", ".", "--offline")
        self.assertFalse([r for r in graph["relations"] if r["kind"] == "call"])
        self.assertEqual([i["reason"] for i in graph["issues"]], ["dynamic"])

    def test_variadic_interface_bindings_include_each_concrete_argument(self):
        self.module("""package demo
type Store interface { Save() }
type Disk struct{}
type Memory struct{}
func (Disk) Save() {}
func (*Memory) Save() {}
func Use(n int, stores ...Store) {}
func Run(stores []Store) {
    Use(0)
    Use(1, Disk{}, &Memory{})
    Use(2, stores...)
}
""")
        graph = self.call("build", ".", "--offline")
        self.assertEqual(graph["issues"], [])
        objects = graph["objects"]
        implementations = [r for r in graph["relations"] if r.get("semantic") == "code.implements"]
        self.assertCountEqual([(objects[r["sourceId"]]["name"] or objects[r["sourceId"]]["signature"],
                                objects[r["targetId"]]["name"]) for r in implementations],
                              [("Disk", "Store"), ("*Memory", "Store"), ("Save", "Save"), ("Save", "Save")])

    def test_pointer_only_implementation(self):
        self.module("package demo\ntype Store interface { Save() }\ntype Disk struct{}\n"
                    "func (*Disk) Save() {}\nfunc Run(s Store) {s.Save()}\n"
                    "func Start() {d := Disk{}; d.Save(); Run(&d)}\n")
        graph = self.call("build", ".", "--offline")
        self.assertEqual(graph["issues"], [])
        self.assertFalse([r for r in graph["relations"] if r.get("semantic") == "code.implements"
                          and graph["objects"][r["sourceId"]]["name"] == "Disk"])
        self.assertCountEqual([graph["objects"][r["targetId"]]["kind"]
                               for r in graph["relations"] if r["kind"] == "call"],
                              ["function", "method", "interface_method"])

    def test_ambiguous_selector(self):
        self.module("package demo\ntype X struct{}\ntype Y struct{}\n"
                    "func (X) Save() {}\nfunc (Y) Save() {}\n"
                    "type Both struct{X; Y}\nfunc Run(b Both) { b.Save(); _ = b.Save }\n")
        graph = self.call("build", ".", "--offline")
        self.assertFalse([r for r in graph["relations"] if r["kind"] == "call"])
        self.assertCountEqual([(i["kind"], i["reason"]) for i in graph["issues"]],
                              [("call", "ambiguous"), ("reference", "ambiguous")])

    def test_dependency_unavailable(self):
        self.module('package demo\nimport m "example.invalid/absent"\n'
                    'func Save() {}\nfunc Run() {Save(); m.Load()}\n')
        graph = self.call("build", ".", "--offline")
        self.assertEqual([graph["objects"][r["targetId"]]["name"]
                          for r in graph["relations"] if r["kind"] == "call"], ["Save"])
        self.assertFalse([r for r in graph["relations"] if r.get("semantic") == "code.imports"])
        self.assertIn(("call", "missing_context"), [(i.get("kind"), i["reason"])
                                                    for i in graph["issues"]])
        self.assertIn("partial", [i.get("coverage") for i in graph["issues"]])
        self.assertFalse((self.root / "go.sum").exists())

    def test_missing_transitive_dependency_preserves_known_calls(self):
        app = self.make_module("app", "example.org/app",
                               'package app\nimport "example.org/dep"\n'
                               'func Run() { dep.Known(); dep.Lookup().Write() }\n')
        self.make_module("lib", "example.org/dep",
                         'package dep\nimport "example.invalid/missing"\n'
                         'func Lookup() missing.X { return missing.X{} }\nfunc Known() {}\n')
        with (app / "go.mod").open("a") as mod:
            mod.write("require example.org/dep v0.0.0\nreplace example.org/dep => ../lib\n")
        graph = self.call("build", "app", "--offline")
        self.assertCountEqual([graph["objects"][r["targetId"]]["name"] for r in graph["relations"]
                               if r["kind"] == "call"], ["Known", "Lookup"])
        self.assertEqual([(i["reason"], i["coverage"]) for i in graph["issues"] if "project" in i],
                         [("missing_context", "partial")])

    def test_sdk_is_not_downloaded(self):
        self.module("package demo\nfunc Run() {}\n")
        (self.root / "go.mod").write_text("module example.org/demo\n\ngo 1.999.0\n")
        err = self.call("build", ".", "--offline", status=1)
        self.assertEqual(err["code"], "analysis_failed")

    def test_no_sdk_or_wrong_sdk(self):
        self.sample()
        with patch.dict(os.environ, {"PATH": ""}):
            error = self.call("build", ".", "--offline", status=1)
            self.assertEqual(error["code"], "analysis_failed")
        config = {"projects": [{"root": ".", "environment": {"goRoot": "."}}]}
        (self.root / "codegraph.json").write_text(json.dumps(config))
        err = self.call("build", ".", "--offline", status=1)
        self.assertIn("goRoot", err["message"])

    def test_offline_without_pack(self):
        self.sample()
        isolated = self.root / self.cli.name
        shutil.copy(self.cli, isolated)
        self.cli = isolated
        with patch.dict(os.environ, {k: str(self.root) for k in ("HOME", "XDG_CACHE_HOME", "LocalAppData")}):
            e = self.call("build", ".", "--offline", status=1)
        self.assertEqual(e["code"], "analysis_failed")
        self.assertIn("codegraph-go", e["message"])

    def test_invalid_config_cannot_select_executable(self):
        self.sample()
        for data in ('{"version": 1, "version": 1}',
                     '{"projects": [{"root": ".", "environment": {"url": "x"}}]}',
                     '{"projects": [{"root": ".", "language": "rust"}]}'):
            (self.root / "codegraph.json").write_text(data)
            result = self.call("build", ".", "--offline", status=2)
            self.assertEqual(result["code"], "invalid_configuration")

    def test_shadowing_generics_and_nested_callers(self):
        self.module("package demo\ntype Box[T any] struct{Value T}\n"
                    "func (b Box[T]) Save() {}\n"
                    "func Run(b Box[int]) {\n"
                    " b.Save()\n"
                    " func() { b := Box[string]{}; b.Save() }()\n"
                    " b.Save()\n}\n")
        graph = self.call("build", ".", "--offline")
        self.assertEqual(graph["issues"], [])
        objects = graph["objects"]
        calls = [r for r in graph["relations"] if r["kind"] == "call"
                 and objects[r["targetId"]]["name"] == "Save"]
        self.assertEqual(len({c["targetId"] for c in calls}), 1)
        self.assertCountEqual([(objects[c["sourceId"]]["kind"], objects[c["receiverId"]]["kind"])
                               for c in calls], [("function", "parameter")] * 2
                              + [("function_literal", "local_variable")])

    def test_explicit_module_bypasses_workspace(self):
        self.module("package demo\nfunc Run() {}\n")
        (self.root / "go.work").write_text("go 1.23.0\nuse ./missing\n")
        (self.root / "codegraph.json").write_text('{"projects":[{"root":".","projectFile":"go.mod"}]}')
        self.assertFalse(self.call("build", ".", "--offline")["issues"])

    def test_unusable_workspace_marker_never_falls_back_to_module(self):
        self.module("package demo\nfunc Run() {}\n")
        cfg = self.root / "codegraph.json"
        with tempfile.TemporaryDirectory() as outside:
            target = Path(outside) / "go.work"
            target.write_text("go 1.23.0\nuse .\n")
            (self.root / "go.work").symlink_to(target)
            for project in (None, {"root": "."}, {"root": ".", "language": "go"}):
                if project:
                    cfg.write_text(json.dumps({"projects": [project]}))
                self.assertEqual(self.call("build", ".", "--offline", status=2)["code"],
                                 "invalid_configuration")
            target.unlink()
            self.assertEqual(self.call("build", ".", "--offline", status=2)["code"],
                             "invalid_configuration")
            cfg.write_text('{"projects":[{"root":".","projectFile":"go.mod"}]}')
            self.assertFalse(self.call("build", ".", "--offline")["issues"])

    def test_config_uses_caller_temp_paths_even_when_children_are_isolated(self):
        self.module("package demo\nfunc Run() {}\n")
        scratch = self.root / "caller"
        (scratch / "cache").mkdir(parents=True)
        config = self.root / "codegraph.json"
        for name in ("TMPDIR", "TEMP", "TMP"):
            with self.subTest(name=name), patch.dict(os.environ, {name: str(scratch)}):
                ref = "${" + name + "}"
                project = {"root": ".", "environment": {"goModCache": ref + "/cache"}}
                config.write_text(json.dumps({"projects": [project]}))
                self.assertFalse(self.call("build", ".", "--offline")["issues"])
                del os.environ[name]
                project["environment"]["goModCache"] = ref
                config.write_text(json.dumps({"projects": [project]}))
                self.assertEqual(self.call("build", ".", "--offline", status=1)["code"],
                                 "analysis_failed")
                self.assertFalse(list(scratch.glob("codegraph-*")))

    def test_offline_with_real_archived_pack(self):
        import hashlib
        import sys
        import tarfile
        import zipfile

        expected = self.sample(fixed=True)
        goos, arch, build_cache = subprocess.check_output(
            ["go", "env", "GOHOSTOS", "GOHOSTARCH", "GOCACHE"], text=True
        ).splitlines()
        platform = f"{goos}_{arch}"
        version = read("analyzers/go/pack.json")["version"]
        asset = f"codegraph-go_{version}_{platform}" + (".zip" if EXE else ".tar.gz")
        archive = Path(os.environ.get("CODEGRAPH_DIST", ROOT / "dist")) / asset
        name = "codegraph-go" + EXE
        if EXE:
            with zipfile.ZipFile(archive) as z:
                payload = z.read(name)
        else:
            with tarfile.open(archive) as z:
                payload = z.extractfile(name).read()
        self.assertEqual(payload, (self.bin / name).read_bytes())
        home = self.root / "cache-home"
        cache = home / "Library/Caches" if sys.platform == "darwin" else home
        program = (cache / "codegraph/analyzers/go" / version / platform
                   / hashlib.sha256(payload).hexdigest() / name)
        program.parent.mkdir(parents=True)
        program.write_bytes(payload)
        program.chmod(0o700)
        isolated = self.root / self.cli.name
        shutil.copy(self.cli, isolated)
        self.cli = isolated
        env = {k: str(home) for k in ("HOME", "XDG_CACHE_HOME", "LOCALAPPDATA")}
        with patch.dict(os.environ, {**env, "GOCACHE": build_cache}):
            self.assertGraph(self.call("build", ".", "--offline"), expected)

    def test_package_initializer_and_unknown_reference(self):
        self.module("package demo\nfunc Count() int {return 1}\nvar value = Count()\n"
                    "func Run() { _ = missing }\n")
        graph = self.call("build", ".", "--offline")
        obj = graph["objects"]
        call, = [r for r in graph["relations"] if r["kind"] == "call"]
        self.assertEqual(obj[call["targetId"]]["name"], "Count")
        self.assertEqual(obj[call["sourceId"]]["kind"], "package_initializer")
        issue, = graph["issues"]
        self.assertEqual((issue["reason"], issue["kind"]), ("unresolved", "reference"))
        self.assertEqual(issue["site"]["start"], [3, 17])

    def test_pointer_identity_and_interface_assertion(self):
        self.module("""package demo
type Store interface { Save() }
type Disk struct{}
func (*Disk) Save() {}
var _ Store = (*Disk)(nil)
func Run(p *Disk, s Store) {
    d := Disk{}
    q := &d
    q.Save()
    p.Save()
    s.Save()
}
""")
        graph = self.call("build", ".", "--offline")
        self.assertEqual(graph["issues"], [])
        objects = graph["objects"]
        ids = {o["name"]: k for k, o in objects.items()}
        ptr, = [k for k, o in objects.items() if o["kind"] == "pointer_type"]
        self.assertEqual((objects[ptr]["origin"], objects[ptr]["name"],
                          objects[ptr]["declarations"]), ("implicit", None, []))
        def edges(semantic):
            return {(r["sourceId"], r["targetId"]) for r in graph["relations"]
                    if r.get("semantic") == semantic}
        self.assertEqual(edges("go.element_type"), {(ptr, ids["Disk"])})
        self.assertTrue({(ids["p"], ptr), (ids["q"], ptr), (ids["d"], ids["Disk"])}
                        <= edges("code.has_type"))
        method, = [k for k, o in objects.items() if o["kind"] == "method"]
        abstract, = [k for k, o in objects.items() if o["kind"] == "interface_method"]
        self.assertEqual(edges("code.implements"), {(ptr, ids["Store"]), (method, abstract)})
        self.assertCountEqual([(r["receiverId"], r["targetId"]) for r in graph["relations"]
                               if r["kind"] == "call"],
                              [(ids["p"], method), (ids["q"], method), (ids["s"], abstract)])

    def test_promoted_method_and_embedded_interface_provenance(self):
        self.module("""package demo
type A interface{ Save() }
type B interface{ Save() }
type Store interface{ A; B }
type Disk struct{}
func (Disk) Save() {}
type Wrapper struct{ Disk }
func New() Store { return Wrapper{} }
func Run(w Wrapper) { w.Save(); New().Save() }
""")
        g = self.call("build", ".", "--offline")
        self.assertEqual(g["issues"], [])
        objs = g["objects"]
        ids = {v["name"]: k for k, v in objs.items() if v["kind"] != "field"}
        by_owner = {objs[v["parentId"]]["name"]: k for k, v in objs.items() if v["name"] == "Save"}
        self.assertEqual(set(by_owner), {"A", "B", "Disk"})
        self.assertCountEqual([(e["sourceId"], e["targetId"]) for e in g["relations"]
                               if e.get("semantic") == "code.implements"],
                              [(ids["Wrapper"], ids["Store"]), (by_owner["Disk"], by_owner["A"]),
                               (by_owner["Disk"], by_owner["B"])])
        calls = [r for r in g["relations"] if r["kind"] == "call"
                 and objs[r["targetId"]]["name"] == "Save"]
        direct, indirect = sorted(calls, key=lambda c: c["site"]["start"])
        self.assertEqual((direct["receiverId"], direct["targetId"]), (ids["w"], by_owner["Disk"]))
        self.assertNotIn("receiverId", indirect)
        self.assertIn(indirect["targetId"], (by_owner["A"], by_owner["B"]))

    def test_generic_interface_conversion_is_instance_specific(self):
        self.module("""package demo
type Reader[T any] interface{ Read() T }
type Box[T any] struct{ V T }
func (b Box[T]) Read() T { return b.V }
func Run(other Box[string]) {
    n := Box[int]{}
    r := Reader[int](n)
    _ = r.Read()
    _ = other.Read()
}
""")
        g = self.call("build", ".", "--offline")
        self.assertEqual(g["issues"], [])
        objs = g["objects"]
        names = {k: o["name"] for k, o in objs.items()}
        types = {names[r["sourceId"]]: r["targetId"] for r in g["relations"]
                 if r.get("semantic") == "code.has_type"}
        self.assertNotEqual(types["n"], types["other"])
        self.assertEqual(objs[types["n"]]["signature"], "Box[int]")
        self.assertEqual(objs[types["r"]]["signature"], "Reader[int]")
        self.assertEqual([(r["sourceId"], r["targetId"]) for r in g["relations"]
                          if r.get("semantic") == "code.implements"
                          and objs[r["sourceId"]]["category"] == "type"],
                         [(types["n"], types["r"])])
        self.assertCountEqual([objs[r["targetId"]]["kind"] for r in g["relations"]
                               if r["kind"] == "call"], ["interface_method", "method"])
        self.assertTrue(any(names[r["targetId"]] == "V" and r.get("semantic") == "code.reads"
                            for r in g["relations"]))

    def test_constants_keep_declared_and_inferred_types(self):
        self.module("""package demo
type Count int
const N Count = 1
const M = Count(2)
func Run() { const A, B Count = N, M; const C = B }
""")
        graph = self.call("build", ".", "--offline")
        self.assertEqual(graph["issues"], [])
        objects = graph["objects"]
        edges = [r for r in graph["relations"] if r.get("semantic") == "code.has_type"
                 and objects[r["sourceId"]]["kind"] == "constant"]
        self.assertCountEqual([(objects[r["sourceId"]]["name"], objects[r["targetId"]]["name"], r["kind"])
                               for r in edges], [(n, "Count", "reference") for n in ("N", "A", "B")]
                              + [(n, "Count", "structural") for n in ("M", "C")])
        self.assertFalse(any(r.get("semantic") == "code.type_use" and r["site"]["start"][0] == 2
                             for r in graph["relations"]))

    def test_range_assignment_and_keyed_field_writes(self):
        self.module("""package demo
type Data struct{ N int }
func Run(xs []int, i, v int, d Data) {
    for i, v = range xs { }
    for d.N = range xs { }
    _ = Data{N:v}
    _ = map[int]int{i:v}
}
""")
        graph = self.call("build", ".", "--offline")
        self.assertEqual(graph["issues"], [])
        accesses = [(r["site"]["start"][0], graph["objects"][r["targetId"]]["name"], r["semantic"])
                    for r in graph["relations"] if r.get("semantic") in ("code.reads", "code.writes")]
        self.assertCountEqual(accesses, [
            (3, "i", "code.writes"), (3, "v", "code.writes"), (3, "xs", "code.reads"),
            (4, "d", "code.reads"), (4, "N", "code.writes"), (4, "xs", "code.reads"),
            (5, "N", "code.writes"), (5, "v", "code.reads"),
            (6, "i", "code.reads"), (6, "v", "code.reads"),
        ])

    def test_read_modify_write_sites(self):
        self.module("package demo\nfunc Run(n int) {\n n++\n n += 1\n n = 2\n}\n")
        g = self.call("build", ".", "--offline")
        self.assertCountEqual([(r["site"]["start"][0], r["semantic"]) for r in g["relations"]
                               if g["objects"][r["targetId"]]["name"] == "n"],
                              [(2, "code.reads"), (2, "code.writes"), (3, "code.reads"),
                               (3, "code.writes"), (4, "code.writes")])

    def make_module(self, sub, path, src):
        folder = self.root / sub
        folder.mkdir(parents=True, exist_ok=True)
        (folder / "go.mod").write_text(f"module {path}\n\ngo 1.23.0\n")
        (folder / "code.go").write_text(src)
        return folder

    def test_workspace_cross_repo_binding(self):
        self.make_module("app", "example.org/app", """package app
import db "example.org/db"
func Run(s db.Store) { s.Save() }
func Start() { Run(&db.Disk{}) }
""")
        self.make_module("db", "example.org/db", """package db
type Store interface { Save() }
type Disk struct{}
func (*Disk) Save() {}
""")
        self.make_module("unused", "example.org/unlisted", "package unused\nfunc Save(){}\n")
        for sub in ("app", "db"):
            (self.root / sub / ".git").mkdir()
        (self.root / "go.work").write_text("go 1.23.0\nuse (\n ./app\n ./db\n)\n")
        def snapshot():
            return {f: f.read_bytes() for f in self.root.rglob("*") if f.is_file()}
        before = snapshot()
        g = self.call("build", ".", "--offline")
        self.assertEqual(snapshot(), before)
        self.assertEqual(g["issues"], [])
        o = g["objects"]
        self.assertCountEqual([x["name"] for x in o.values() if x["kind"] == "package"], ["app", "db"])
        target, = [o[r["targetId"]] for r in g["relations"] if r["kind"] == "call"
                   and o[r["targetId"]]["name"] == "Save"]
        self.assertEqual(target["kind"], "interface_method")
        self.assertEqual(target["declarations"][0]["file"], "db/code.go")
        self.assertIn(("pointer_type", "interface"),
                      [(o[r["sourceId"]]["kind"], o[r["targetId"]]["kind"])
                       for r in g["relations"] if r.get("semantic") == "code.implements"])

    def test_workspace_replace_and_sibling_members(self):
        self.make_module("repos/client", "example.org/client", """package client
import "example.org/dep"
import "example.org/sibling"
func Use() { dep.External(); sibling.Local() }
""")
        self.make_module("repos/sibling", "example.org/sibling", "package sibling\nfunc Local(){}\n")
        self.make_module("third_party/lib", "example.org/dep", "package dep\nfunc External(){}\n")
        with (self.root / "repos/client/go.mod").open("a") as mod:
            mod.write("require example.org/dep v0.0.0\n")
        workspace = self.root / "config"
        workspace.mkdir()
        (workspace / "go.work").write_text("go 1.23.0\nuse (\n ../repos/client\n ../repos/sibling\n)\n"
                                           "replace example.org/dep => ../third_party/lib\n")
        (self.root / "codegraph.json").write_text(
            '{"projects":[{"root":"config","projectFile":"go.work"}]}')
        g = self.call("build", ".", "--offline")
        self.assertEqual(g["issues"], [])
        targets = [g["objects"][r["targetId"]] for r in g["relations"] if r["kind"] == "call"]
        self.assertCountEqual([(o["name"], o.get("origin", "source")) for o in targets],
                              [("External", "external"), ("Local", "source")])

    def test_workspace_and_module_vendor_offline(self):
        self.module('package demo\nimport "example.invalid/dep"\nfunc Call() { dep.Save() }\n')
        with (self.root / "go.mod").open("a") as mod:
            mod.write("require example.invalid/dep v1.2.3\n")
        dep = self.root / "vendor/example.invalid/dep"
        dep.mkdir(parents=True)
        (dep / "lib.go").write_text("package dep\nfunc Save(){}\n")
        for workspace in [False, True]:
            with self.subTest(workspace=workspace):
                if workspace:
                    (self.root / "go.work").write_text("go 1.23.0\nuse .\n")
                (self.root / "vendor/modules.txt").write_text(
                    ("## workspace\n" if workspace else "") +
                    "# example.invalid/dep v1.2.3\n## explicit; go 1.23.0\nexample.invalid/dep\n")
                g = self.call("build", ".", "--offline")
                self.assertEqual(g["issues"], [])
                save, = [o for o in g["objects"].values() if o["name"] == "Save"]
                self.assertEqual((save["origin"], save["declarations"]), ("external", []))
                self.assertFalse((self.root / "go.sum").exists())
                self.assertFalse((self.root / "go.work.sum").exists())

    def test_independent_modules_do_not_share_ids_or_receivers(self):
        for folder in ("a", "b", "vendor/ignore", ".cache/third"):
            self.make_module(folder, "example.org/repeated", """package same
type Disk struct{}
func (Disk) Save() {}
func Run(d Disk) { d.Save(); d.Missing() }
""")
        for configured in (False, True):
            if configured:
                (self.root / "codegraph.json").write_text(
                    '{"projects":[{"root":"a","language":"go"},{"root":"b","projectFile":"go.mod"}]}')
            g = self.call("build", ".", "--offline")
            objs = g["objects"]
            def file(key):
                return objs[key]["declarations"][0]["file"]
            calls = [r for r in g["relations"] if r["kind"] == "call"]
            self.assertCountEqual([file(r["sourceId"]) for r in calls], ["a/code.go", "b/code.go"])
            for call in calls:
                self.assertEqual(file(call["targetId"]), file(call["sourceId"]))
                self.assertEqual(objs[call["receiverId"]]["parentId"], call["sourceId"])
            self.assertCountEqual([(i["reason"], file(i["sourceId"]), i["site"]["file"])
                                   for i in g["issues"]],
                                  [("unresolved", f"{p}/code.go", f"{p}/code.go") for p in ("a", "b")])

    def test_partial_projects_and_total_failure(self):
        self.make_module("good", "example.org/good", "package good\nfunc Save() {}\n")
        bad = self.make_module("bad", "example.org/bad", "package bad\n")
        (bad / "go.mod").write_text("module example.org/bad\ngo 1.999.0\n")
        self.make_module("env", "example.org/env", "package env\n")
        projects = [{"root": "bad"}, {"root": "env", "environment": {"goRoot": "missing-sdk"}}]
        cfg = self.root / "codegraph.json"
        cfg.write_text(json.dumps({"projects": [*projects, {"root": "good"}]}))
        graph = self.call("build", ".", "--offline")
        self.assertCountEqual([obj["name"] for obj in graph["objects"].values()], ["good", "Save"])
        self.assertCountEqual([(i["project"]["root"], i["coverage"], i["reason"])
                               for i in graph["issues"]],
                              [("bad", "none", "missing_context"), ("env", "none", "missing_context")])
        self.assertNotIn(str(self.root), json.dumps(graph))
        self.assertNotIn("missing-sdk", json.dumps(graph))
        cfg.write_text(json.dumps({"projects": projects}))
        failure = self.call("build", ".", "--offline", status=1)
        self.assertEqual(failure["code"], "analysis_failed")

    def test_workspace_members_are_loaded_once(self):
        self.make_module("sibling", "example.org/lib", "package lib\nfunc OnlyOnce() {}\n")
        (self.root / "ws").mkdir()
        (self.root / "ws/go.work").write_text("go 1.23.0\nuse ../sibling\n")
        for explicit in (False, True):
            if explicit:
                (self.root / "codegraph.json").write_text(
                    '{"projects":[{"root":"ws"},{"root":"sibling"}]}')
            g = self.call("build", ".", "--offline")
            self.assertCountEqual([o["name"] for o in g["objects"].values()], ["lib", "OnlyOnce"])

    def test_missing_dependency_is_scoped_to_workspace_member(self):
        self.make_module("api", "example.org/api", "package api\nfunc Good() {}\n")
        self.make_module("client", "example.org/client",
                         'package client\nimport "example.org/api"\nimport bad "example.invalid/missing"\n'
                         'func Run() { api.Good(); bad.Fetch() }\n')
        (self.root / "go.work").write_text("go 1.23.0\nuse (\n ./api\n ./client\n)\n")
        g = self.call("build", ".", "--offline")
        self.assertEqual([(i["project"]["root"], i["project"]["projectFile"], i["coverage"])
                          for i in g["issues"] if "project" in i], [("client", "go.mod", "partial")])
        self.assertEqual([g["objects"][r["targetId"]]["name"] for r in g["relations"]
                          if r["kind"] == "call"], ["Good"])

    def test_incomplete_method_signature_cannot_prove_implementation(self):
        self.module("""package demo
type Store interface { Save(Missing) }
type Disk struct{}
func (Disk) Save(OtherMissing) {}
var _ Store = Disk{}
""")
        g = self.call("build", ".", "--offline")
        self.assertTrue(g["issues"])
        self.assertFalse([r for r in g["relations"] if r.get("semantic") == "code.implements"])

    def test_workspace_honors_platform_and_excludes_tests(self):
        source = self.make_module("lib", "example.org/lib", "package lib\nfunc Run(){ Platform() }\n")
        (self.root / "go.work").write_text("go 1.23.0\nuse ./lib\n")
        for name in ("linux", "windows"):
            (source / f"os_{name}.go").write_text("package lib\nfunc Platform() {}\n")
        (source / "extra.go").write_text("//go:build accidental\n\npackage lib\nfunc Extra() {}\n")
        (source / "code_test.go").write_text("package lib\nfunc InTests() {}\n")
        with patch.dict(os.environ, GOOS="linux", GOARCH="amd64", GOFLAGS="-tags=accidental",
                        GOPACKAGESDRIVER="not-an-allowed-driver"):
            g = self.call("build", ".", "--offline")
        self.assertEqual(g["issues"], [])
        self.assertCountEqual([o["name"] for o in g["objects"].values()], ["lib", "Run", "Platform"])
        call, = [r for r in g["relations"] if r["kind"] == "call"]
        self.assertEqual(g["objects"][call["targetId"]]["declarations"][0]["file"],
                         "lib/os_linux.go")

    def test_unknown_embedded_requirement_is_not_an_empty_interface(self):
        self.module("""package demo
type Store interface { Missing; Save() }
type Disk struct{}
func (Disk) Save() {}
var _ Store = Disk{}
""")
        g = self.call("build", ".", "--offline")
        self.assertTrue(g["issues"])
        self.assertFalse([r for r in g["relations"] if r.get("semantic") == "code.implements"])


if __name__ == "__main__":
    unittest.main()
