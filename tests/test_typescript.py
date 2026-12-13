"""Acceptance through a separately distributed pack and the public CLI."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

from jsonschema import Draft202012Validator
from test_contract import read, unique_keys


@unittest.skipUnless(os.environ.get("CODEGRAPH_TYPESCRIPT_BIN"), "requires a built TypeScript bundle")
class TypeScriptTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tools = Path(os.environ["CODEGRAPH_TYPESCRIPT_BIN"]).resolve()
        cls.cli = cls.tools / ("codegraph.exe" if os.name == "nt" else "codegraph")
        cls.graph = Draft202012Validator(read("schema/codegraph.schema.json"))

    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name).resolve()

    def write(self, name, data):
        path = self.root / name
        path.parent.mkdir(exist_ok=True, parents=True)
        path.write_text(data, encoding="utf-8")

    def build(self, *files, error=None):
        args = [self.cli, "build", self.root, "--offline"]
        for name in files:
            args += ["--file", name]
        result = subprocess.run(args, capture_output=True, text=True, timeout=50)
        self.assertEqual(result.returncode, 2 if error else 0, result.stderr or result.stdout[:300])
        if error:
            self.assertFalse(result.stdout)
            self.assertEqual(json.loads(result.stderr)["code"], error)
            return
        self.assertFalse(result.stderr)
        data = json.loads(result.stdout, object_pairs_hook=unique_keys)
        self.graph.validate(data)
        self.objects = data["objects"]
        self.edges = data["relations"]
        self.issues = data["issues"]

    def named(self, name):
        matches = [key for key, obj in self.objects.items() if obj["name"] == name]
        self.assertEqual(len(matches), 1, name)
        return matches[0]

    def store(self):
        self.write("tsconfig.json", json.dumps({"compilerOptions": {"strict": True, "target": "ES2022",
            "module": "esnext", "moduleResolution": "bundler", "paths": {"@api": ["./exports.ts"]}}}))
        self.write("exports.ts", 'export type { Store as DB } from "./store";')
        self.write("store.ts", "export interface Store {\n save(k:string):void;\n save(k:number):void;\n}\n"
                   "export class Disk implements Store { save(key:number|string){ hidden() } }\nfunction hidden(){}")
        self.write("run.ts", 'import type { DB as Repo } from "@api";\n'
                   'export function run(s: Repo, x: any){\n const local = s;\n s.save("a");\n local.save(1);\n'
                   ' s.save(true);\n x.save(1);\n}')

    def test_overloads_receivers_and_recovery(self):
        self.store()
        self.build("run.ts")
        store, run = self.named("Store"), self.named("run")
        self.assertTrue(self.objects[store]["extensions"]["code.declaration_only"])
        self.assertFalse(any(o["name"] in ("Disk", "hidden") for o in self.objects.values()))
        calls = [e for e in self.edges if e["kind"] == "call"]
        self.assertEqual(len(calls), 2)
        for edge, name, row in zip(calls, ("s", "local"), (1, 2)):
            self.assertEqual((edge["sourceId"], edge["receiverId"]), (run, self.named(name)))
            obj = self.objects[edge["targetId"]]
            self.assertEqual((obj["parentId"], obj["declarations"][0]["start"]), (store, [row, 1]))
        types = {(e["sourceId"], e["targetId"], e["kind"]) for e in self.edges if e.get("semantic") == "code.has_type"}
        self.assertIn((self.named("s"), store, "reference"), types)
        self.assertIn((self.named("local"), store, "structural"), types)
        self.assertCountEqual([(i["site"]["start"][0], i["reason"]) for i in self.issues if "site" in i],
                              [(5, "unresolved"), (6, "dynamic")])

    def test_mixed_languages_and_file_boundary(self):
        self.write("go.mod", "module example.org/demo\ngo 1.23.0\n")
        self.write("run.go", "package app\nfunc Run() { Save() }\nfunc Save(){}\n")
        self.write("tsconfig.json", '{"compilerOptions":{"allowJs":true,"checkJs":true}}')
        self.write("helper.js", "export function inc(n){return next(n)}\nfunction next(n){return n+1}")
        self.write("index.ts", 'import { inc as plus } from "./helper.js";\nexport function f(){ return plus(1) }')
        self.build("index.ts", "run.go")
        self.assertEqual({x["language"] for x in self.objects.values()}, {"typescript","javascript","go"})
        self.assertCountEqual([self.objects[e["targetId"]]["name"] for e in self.edges if e["kind"] == "call"],
                              ["inc", "Save"])
        self.assertTrue(self.objects[self.named("inc")]["extensions"]["code.declaration_only"])
        self.assertFalse(any(o["name"] == "next" for o in self.objects.values()))
        self.assertTrue(any(e.get("semantic") == "code.imports" and e["targetId"] == self.named("inc")
                            for e in self.edges))
        self.build()
        self.assertEqual([e["sourceId"] for e in self.edges if e["kind"] == "call" and
                          e["targetId"] == self.named("next")], [self.named("inc")])

    def test_full_graph_implements_receivers_and_reads(self):
        self.store()
        self.build()
        self.assertIn((self.named("Disk"), self.named("Store")), [(e["sourceId"], e["targetId"])
                      for e in self.edges if e.get("semantic") == "code.implements"])
        self.assertEqual([e["site"]["start"] for e in self.edges if e.get("semantic") == "code.reads"
                          and e["targetId"] == self.named("s")], [[2, 15], [3, 1], [5, 1]])
        self.assertIn("hidden", [self.objects[e["targetId"]]["name"] for e in self.edges if e["kind"] == "call"])

    def test_solution_project_references_without_dist(self):
        self.write("tsconfig.json", '{"files":[],"references":[{"path":"lib"},{"path":"app"}]}')
        self.write("lib/tsconfig.json", '{"compilerOptions":{"composite":true,"outDir":"dist"}}')
        self.write("lib/store.ts", "export function save(){ return 1 }")
        self.write("app/tsconfig.json", '{"compilerOptions":{"composite":true},"references":[{"path":"../lib"}]}')
        self.write("app/run.ts", 'import { save } from "../lib/store";\nexport function run(){ return save(); }')
        for selection in [(), ("app/run.ts",)]:
            with self.subTest(selection=selection):
                self.build(*selection)
                save = self.named("save")
                self.assertEqual(self.objects[save]["declarations"][0]["file"], "lib/store.ts")
                self.assertEqual([e["targetId"] for e in self.edges if e["kind"] == "call"], [save])
                self.assertFalse((self.root / "lib/dist").exists())
        self.build("lib/tsconfig.json", error="invalid_request")

    def test_merged_interface_and_shadowed_locals(self):
        self.write("tsconfig.json", '{"compilerOptions":{"strict":true}}')
        self.write("types.ts", "interface Shape { x: number }\ninterface Shape { y: number }")
        self.write("main.ts", "function f(x: Shape){ let i=0; { let i=1; i++; } return x.y+i; }")
        self.build()
        self.assertEqual(len(self.objects[self.named("Shape")]["declarations"]), 2)
        bindings = [k for k, obj in self.objects.items() if obj["name"] == "i"]
        self.assertEqual(len(bindings), 2)
        self.assertEqual(len({e["targetId"] for e in self.edges if e.get("semantic") == "code.reads"
                              and e["targetId"] in bindings}), 2)

    def test_jsconfig_and_typescript_declaration_boundary(self):
        self.write("jsconfig.json", '{"compilerOptions":{"checkJs":true}, "exclude":["ignored.js"]}')
        self.write("ignored.js", 'function ignored(){}')
        self.write("index.js", 'import { save } from "./store.js"; class C { static { save() } }')
        self.write("store.js", 'export function save(){}')
        self.build("ignored.js", error="invalid_request")
        self.build("index.js")
        call, = [e for e in self.edges if e["kind"] == "call"]
        self.assertEqual(self.objects[call["sourceId"]]["kind"], "static_block")
        self.assertEqual(self.objects[call["targetId"]]["language"], "javascript")
        self.assertEqual(call["targetId"], self.named("save"))

    def test_program_closure_utf16_and_missing_dependency(self):
        self.write("tsconfig.json", '{"files":["main.ts"],"compilerOptions":{"strict":true}}')
        self.write("main.ts", 'import { run } from "./run";\nimport { missing } from "absent";\n'
                   'export function f(x: Unbound){ /*😀*/ run(); missing(); }')
        self.write("run.ts", "export function run(){ inner() }\nfunction inner(){}")
        self.write("outside.ts", "export function unrelated(){}")
        self.build()
        self.assertEqual({self.objects[e["targetId"]]["name"] for e in self.edges if e["kind"] == "call"},
                         {"run", "inner"})
        site, = [e["site"] for e in self.edges if e["kind"] == "call" and e["targetId"] == self.named("run")]
        self.assertEqual(site["start"], [2, 38])
        self.assertIn("partial", [i.get("coverage") for i in self.issues if i["reason"] == "missing_context"])
        self.assertTrue(any(i.get("sourceId") == self.named("x") and i["reason"] == "unresolved"
                            for i in self.issues))
        self.assertFalse(any(o["name"] == "unrelated" for o in self.objects.values()))
        self.build("run.ts")
        self.assertEqual([e["targetId"] for e in self.edges if e["kind"] == "call"], [self.named("inner")])
        self.build("outside.ts", error="invalid_request")

    def test_no_fallback_for_invalid_javascript_call(self):
        self.write("jsconfig.json", '{}')
        self.write("main.js", 'function f(n){}\nf(1);\nnotDeclared();')
        self.build()
        self.assertEqual([e["targetId"] for e in self.edges if e["kind"] == "call"], [self.named("f")])
        self.assertIn([2, 0], [issue["site"]["start"] for issue in self.issues if issue.get("kind") == "call"])

    def test_external_declarations_and_unavailable_base(self):
        self.write("tsconfig.json", '{"extends":"./missing-tsconfig.json"}')
        self.write("run.ts", 'export function run() { return 1 }')
        self.write("lib/tsconfig.json", '{"compilerOptions":{"moduleResolution":"bundler","module":"esnext"}}')
        self.write("lib/src.ts", 'import { save } from "lib"; export function ok(){ save() }')
        self.write("lib/node_modules/lib/index.d.ts", 'export declare function save():void')
        self.build()
        self.assertEqual(self.objects[self.named("save")]["origin"], "external")
        self.assertEqual(self.objects[self.named("save")]["declarations"], [])
        self.assertIn((".", "none"), [(i["project"]["root"], i.get("coverage"))
                                      for i in self.issues if "project" in i])

    def test_callback_error_does_not_hide_outer_call(self):
        self.write("tsconfig.json", "{}")
        self.write("main.ts", "\ufefffunction visit(cb: () => void) {}\n"
                   "visit(() => { missing() });\n"
                   "var total = 1; var total = 2; total++;")
        self.build()
        self.assertEqual([e["targetId"] for e in self.edges if e["kind"] == "call"], [self.named("visit")])
        self.assertEqual(self.objects[self.named("visit")]["declarations"][0]["start"], [0, 10])
        self.assertEqual(len(self.objects[self.named("total")]["declarations"]), 2)
        self.assertEqual([i["site"]["start"] for i in self.issues if i.get("kind") == "call"], [[1, 14]])

    def test_compiler_output_options_and_invalid_implementation(self):
        self.store()
        self.write("tsconfig.json", '{"compilerOptions":{"noCheck":true,"traceResolution":true,'
                   '"module":"esnext","moduleResolution":"bundler","paths":{"@api":["./exports.ts"]}}}')
        self.write("invalid.ts", 'import {Store} from "./store";\n'
                   'class Bad implements Store { save(x:boolean){} }')
        self.build()
        self.assertEqual([e["site"]["start"][0] for e in self.edges if e["kind"] == "call"
                          and e["site"]["file"] == "run.ts"], [3, 4])
        self.assertEqual([e["sourceId"] for e in self.edges if e.get("semantic") == "code.implements"],
                         [self.named("Disk")])

    def test_type_instantiations_and_constructor_identity(self):
        self.write("tsconfig.json", '{"compilerOptions":{"strict":true}}')
        self.write("main.ts", 'interface Box<T,U=string> { item:T; other:U }\nclass Disk {}\n'
                   'function f(n: Box<number>, s: Box<string>){ const copy = n; }\n'
                   'const Ctor = Disk, disk = new Disk();')
        self.build()
        types = {self.objects[e["sourceId"]]["name"]: e["targetId"] for e in self.edges
                 if e.get("semantic") == "code.has_type"}
        self.assertNotEqual(types["n"], types["s"])
        self.assertEqual(types["n"], types["copy"])
        self.assertEqual({e["sourceId"] for e in self.edges if e.get("semantic") == "typescript.generic_type"
                          and e["targetId"] == self.named("Box")}, {types["n"], types["s"]})
        self.assertNotEqual(types["Ctor"], types["disk"])
        self.assertEqual(types["disk"], self.named("Disk"))
        ctor, = [self.objects[e["targetId"]] for e in self.edges if e["kind"] == "call"]
        self.assertEqual((ctor["parentId"], ctor["origin"]), (types["disk"], "implicit"))

    def test_independent_interfaces_receivers_and_unresolved_imports(self):
        self.write("tsconfig.json", '{"compilerOptions":{"strict":true}}')
        self.write("lib.ts", "export const present = 1")
        self.write("main.ts", 'import {absent} from "./lib";\n'
                   'interface A { f():void } interface B { g():void }\n'
                   'class C implements A, B { f(){} }\n'
                   'function run(s:A, callbacks:any[], i:number){\n'
                   ' (s!).f(); callbacks[i](); absent(); }')
        self.build()
        self.assertEqual([e["targetId"] for e in self.edges if e.get("semantic") == "code.implements"],
                         [self.named("A")])
        call, = [e for e in self.edges if e["kind"] == "call"]
        self.assertEqual(call["receiverId"], self.named("s"))
        self.assertIn(self.named("i"), [e["targetId"] for e in self.edges if e.get("semantic") == "code.reads"])
        self.assertFalse(any(i["reason"] == "missing_context" for i in self.issues))
        self.assertCountEqual([(i["reason"], i["site"]["start"]) for i in self.issues if i.get("kind") == "call"],
                              [("dynamic", [4, 11]), ("unresolved", [4, 27])])

    def test_type_namespace_and_incomplete_external_signature(self):
        self.write("tsconfig.json", '{"compilerOptions":{"skipLibCheck":true,"module":"esnext","moduleResolution":"bundler"}}')
        self.write("main.ts", 'import { load } from "lib";\nclass C { public constructor(){} }\n'
                   'export function f(d: Date):Date {const x=d; load().go(); const tmp=load(); tmp.go(); return x}')
        self.write("node_modules/lib/index.d.ts", 'import { T } from "absent"; export function load(): T')
        self.build()
        types = {self.objects[e["sourceId"]]["name"]: e["targetId"] for e in self.edges
                 if e.get("semantic") == "code.has_type"}
        self.assertEqual(types["d"], types["x"])
        self.assertEqual(self.objects[types["d"]]["category"], "type")
        self.assertIn(types["d"], [e["targetId"] for e in self.edges if e.get("semantic") == "code.type_use"])
        self.assertEqual(self.objects[self.named("constructor")]["declarations"][0]["start"], [1, 17])
        self.assertIn("partial", [i.get("coverage") for i in self.issues])
        self.assertEqual(["missing_context"] * 2, [i["reason"] for i in self.issues if i.get("kind") == "call"])

    def test_suppressed_overload_failure(self):
        self.write("jsconfig.json", "{}")
        self.write("lib.d.ts", "export function f(x:string):void; export function f(x:number):void;\n"
                   "export function g<T extends string>(x:T):void; export function g<T extends number>(x:T):void")
        self.write("main.js", 'import { f, g } from "./lib";\nf(true);\nf(42);\ng(true);\ng("ok");')
        self.build()
        self.assertEqual([e["site"]["start"] for e in self.edges if e["kind"] == "call"], [[2, 0], [4, 0]])
        self.assertEqual(["unresolved"] * 2, [i["reason"] for i in self.issues if i.get("kind") == "call"])

    def test_inherited_constructor_and_type_aliases(self):
        self.write("tsconfig.json", "{}")
        self.write("lib.ts", 'class Base {constructor(x:number){}} const Parent=Base; interface Parent { p:string }\n'
                   'export class Child extends Parent {}')
        self.write("main.ts", 'import {Child} from "./lib"; new Child(1);\n'
                   'type Id<T=string> = T; function f(a:Id<number>, b:Id<string>, c:Id){}\n'
                   'type Alias<T,U=T> = U; function g(x:Alias<number>, y:Alias<number,number>){}')
        self.build("main.ts")
        call, = [self.objects[e["targetId"]] for e in self.edges if e["kind"] == "call"]
        self.assertEqual(call["parentId"], self.named("Child"))
        self.assertEqual(call["origin"], "implicit")
        self.assertNotIn("Base", [obj["name"] for obj in self.objects.values()])
        types = {self.objects[e["sourceId"]]["name"]: e["targetId"] for e in self.edges
                 if e.get("semantic") == "code.has_type"}
        self.assertNotEqual(types["a"], types["b"])
        self.assertEqual(types["b"], types["c"])
        self.assertEqual(types["x"], types["y"])
        self.build()
        self.assertEqual([e["targetId"] for e in self.edges if e.get("semantic") == "code.extends"],
                         [self.named("Base")])
