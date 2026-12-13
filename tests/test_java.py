"""Java support through the public build and analyzer protocols."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

from jsonschema import Draft202012Validator
from test_contract import read, unique_keys

EXE = ".exe" if os.name == "nt" else ""


@unittest.skipUnless(os.environ.get("CODEGRAPH_JAVA_BIN"), "requires the Java pack")
class JavaTest(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name).resolve()
        self.bin = Path(os.environ["CODEGRAPH_JAVA_BIN"]).resolve()

    def write(self, name, text):
        p = self.root / name
        p.parent.mkdir(exist_ok=True, parents=True)
        p.write_text(text, encoding="utf-8")
        return p

    def invoke(self, *flags, payload=None, status=0, env=None):
        command = ([self.bin / ("codegraph-java" + EXE)] if payload is not None else
                   [self.bin / ("codegraph" + EXE), "build", self.root, "--offline", *flags])
        proc = subprocess.run(command, capture_output=True, text=True, encoding="utf-8", timeout=180,
                              input=json.dumps(payload) if payload else None, env=env)
        self.assertEqual(proc.returncode, status, proc.stderr or proc.stdout[:500])
        self.assertFalse(proc.stdout if status else proc.stderr)
        result = json.loads(proc.stderr if status else proc.stdout, object_pairs_hook=unique_keys)
        schema = "build-error" if status else "codegraph"
        if not status and payload and payload.get("operation") == "plan":
            schema = "protocol/plan"
        Draft202012Validator(read(f"schema/{schema}.schema.json")).validate(result)
        return result

    def test_gradle_requires_caller_trust_during_both_phases(self):
        for marker in ("settings.gradle", "settings.gradle.kts", "build.gradle", "build.gradle.kts"):
            with self.subTest(marker=marker):
                entry = self.write(marker, 'throw RuntimeException("must not execute")')
                project = dict(language="java", root=".", projectFile=marker)
                for request in (None, dict(project=project), dict(operation="plan", projects=[project])):
                    if request:
                        request.update(protocol=1, projectRoot=str(self.root))
                    result = self.invoke(payload=request, status=2,
                                         env=dict(os.environ, CODEGRAPH_TRUST_WORKSPACE="true", JAVA_HOME="invalid"))
                    self.assertEqual(result["code"], "workspace_trust_required")
                    self.assertIn("--trust-workspace", result["message"])
                entry.unlink()

    def pom(self, artifact="app", root="", body=""):
        self.write(root + "pom.xml", f"""<project><modelVersion>4.0.0</modelVersion>
            <groupId>example</groupId><artifactId>{artifact}</artifactId><version>1</version>
            <properties><maven.compiler.release>17</maven.compiler.release></properties>
            {body}</project>""")

    def example(self, base="src/main/java/demo/"):
        self.write(base + "Store.java", """package demo;
public interface Store {
    void save(String name);
    void save(int id);
}
""")
        self.write(base + "Run.java", """package demo;
class Run {
    void run(Store s) {
        var local = s;
        /* 😀 */ local.save(42);
    }
}
""")

    def test_maven_binds_static_interface_overload(self):
        self.pom()
        self.example()
        graph = self.invoke()
        self.assertEqual(graph["issues"], [])
        objects = graph["objects"]
        call, = [r for r in graph["relations"] if r["kind"] == "call"]
        self.assertEqual(objects[call["sourceId"]]["name"], "run")
        self.assertEqual(call["site"]["start"], [4, 23])
        self.assertEqual(objects[call["targetId"]]["declarations"][0]["start"], [3, 9])
        self.assertEqual(objects[call["receiverId"]]["kind"], "local_variable")
        self.assertEqual(objects[call["receiverId"]]["name"], "local")
        types = {(objects[r["sourceId"]]["name"], r["kind"], objects[r["targetId"]]["name"])
                 for r in graph["relations"] if r.get("semantic") == "code.has_type"}
        self.assertIn(("s", "reference", "Store"), types)
        self.assertIn(("local", "structural", "Store"), types)
        self.assertFalse(list(self.root.rglob("*.class")))

    @unittest.skipUnless(os.getenv("GRADLE_HOME"), "requires a local Gradle installation")
    def test_trusted_gradle_kotlin_project_dependency(self):
        self.write("settings.gradle.kts", """rootProject.name = "demo"
include(":lib")
file("configured.txt").writeText("configured")
""")
        self.write("build.gradle.kts", """plugins { java }
dependencies { implementation(project(":lib")) }
""")
        self.write("lib/build.gradle.kts", "plugins { java }\n")
        self.write("lib/src/main/java/example/Api.java",
                   "package example; public class Api { public static void save() { later(); } static void later() {} }")
        file = "src/main/java/example/App.java"
        self.write(file, "package example; class App { void run() { Api.save(); } }")
        self.assertEqual(self.invoke(status=2)["code"], "workspace_trust_required")
        self.assertFalse((self.root / "configured.txt").exists())
        graph = self.invoke("--trust-workspace", "--file", file)
        self.assertEqual(graph["issues"], [])
        self.assertEqual((self.root / "configured.txt").read_text(), "configured")
        call, = [r for r in graph["relations"] if r["kind"] == "call"]
        target = graph["objects"][call["targetId"]]
        self.assertEqual(target["name"], "save")
        self.assertTrue(target["extensions"]["code.declaration_only"])
        self.assertEqual(target["declarations"][0]["file"], "lib/src/main/java/example/Api.java")
        self.assertNotIn("later", [o["name"] for o in graph["objects"].values()])
        self.assertFalse(list(self.root.rglob("*.class")))
        (self.root / "configured.txt").unlink()
        self.assertEqual(self.invoke(status=2)["code"], "workspace_trust_required")
        self.assertFalse((self.root / "configured.txt").exists())

    def test_maven_reactor_keeps_unrelated_modules_out_of_scope(self):
        self.pom("root", body="""<packaging>pom</packaging><modules>
          <module>api</module><module>client</module><module>unrelated</module></modules>""")
        self.pom("api", "api/")
        self.pom("client", "client/", """<dependencies><dependency>
            <groupId>example</groupId><artifactId>api</artifactId><version>1</version>
            </dependency></dependencies>""")
        self.pom("unrelated", "unrelated/")
        self.write("api/src/main/java/demo/Store.java",
                   "package demo; public interface Store { void save(); }")
        self.write("unrelated/src/main/java/demo/Store.java",
                   "package demo; public interface Store { void other(); }")
        file = "client/src/main/java/demo/Run.java"
        self.write(file, "package demo; class Run { void run(Store s) { s.save(); s.other(); } }")
        for args in ((), ("--file", file)):
            graph = self.invoke(*args)
            call, = [r for r in graph["relations"] if r["kind"] == "call"]
            target = graph["objects"][call["targetId"]]
            self.assertEqual(target["declarations"][0]["file"], "api/src/main/java/demo/Store.java")
            self.assertEqual(len([o for o in graph["objects"].values() if o["name"] == "save"]), 1)
            issue, = [i for i in graph["issues"] if i.get("kind") == "call"]
            self.assertEqual(issue["reason"], "unresolved")
            self.assertEqual(bool(target.get("extensions", {}).get("code.declaration_only")), bool(args))

    @unittest.skipUnless(os.getenv("GRADLE_HOME"), "requires a local Gradle installation")
    def test_mixed_build_tools_require_a_choice_and_gradle_uses_its_source_set(self):
        self.pom()
        self.write("build.gradle", """plugins { id 'java' }
sourceSets.main.java.setSrcDirs(['alternate'])
println 'This log must not be on stdout.'
""")
        self.example("alternate/demo/")
        self.assertEqual(self.invoke(status=2)["code"], "invalid_configuration")
        config = self.write("codegraph.json", '{"projects":[{"root":".","buildSystem":"maven"}]}')
        self.assertFalse(self.invoke()["objects"])
        config.write_text('{"projects":[{"root":".","buildSystem":"gradle"}]}')
        self.assertEqual(self.invoke(status=2)["code"], "workspace_trust_required")
        graph = self.invoke("--trust-workspace")
        call, = [r for r in graph["relations"] if r["kind"] == "call"]
        self.assertEqual(call["site"]["file"], "alternate/demo/Run.java")
        self.assertEqual(graph["issues"], [])

    def test_java_overrides_calls_and_execution_owners(self):
        self.pom()
        self.write("src/main/java/Test.java", """interface Store { void save(int n); }
class Base { public void save(int n) {} }
class Disk extends Base implements Store {
    public void save(int n) {}
    int count;
    Runnable action = () -> save(1);
    void run() { Store s = new Disk(); count = 2; s.save(count); }
}
""")
        graph = self.invoke()
        self.assertEqual(graph["issues"], [])
        objects = graph["objects"]
        edges = graph["relations"]

        def parent(key):
            return objects[objects[key]["parentId"]]["name"]

        structural = {(parent(r["sourceId"]), r["semantic"], parent(r["targetId"]))
                      for r in edges if r["kind"] == "structural" and
                      r["semantic"] in ("code.implements", "code.overrides")}
        self.assertEqual(structural, {("Disk", "code.implements", "Store"), ("Disk", "code.overrides", "Base")})
        calls = {(objects[r["sourceId"]]["kind"], parent(r["targetId"]), objects[r["targetId"]]["kind"])
                 for r in edges if r["kind"] == "call"}
        self.assertEqual(calls, {("lambda", "Disk", "method"), ("method", "Disk", "constructor"),
                                 ("method", "Store", "method")})
        self.assertCountEqual([r["semantic"] for r in edges if objects[r["targetId"]]["name"] == "count"],
                              ["code.writes", "code.reads"])

    def test_ambiguous_and_inapplicable_calls_do_not_get_guessed_edges(self):
        self.pom()
        self.write("src/main/java/Bad.java", """class Bad {
    void send(String s) {}
    void send(Integer n) {}
    void ok() {}
    void run() { send(null); send(true); missing(); ok(); }
}
""")
        graph = self.invoke()
        calls = [graph["objects"][r["targetId"]]["name"] for r in graph["relations"] if r["kind"] == "call"]
        self.assertEqual(calls, ["ok"])
        self.assertCountEqual([(i["reason"], i["site"]["start"][1]) for i in graph["issues"]
                               if i.get("kind") == "call"],
                              [("ambiguous", 17), ("unresolved", 29), ("unresolved", 41)])

    def test_duplicate_declarations_do_not_pick_the_first_method(self):
        self.pom()
        self.write("src/main/java/Conflict.java", """class Conflict {
    void save() {}
    void save() {}
    void keep() {}
    void run() { save(); keep(); }
}
""")
        graph = self.invoke()
        self.assertEqual([graph["objects"][r["targetId"]]["name"]
                          for r in graph["relations"] if r["kind"] == "call"], ["keep"])
        self.assertTrue(any(i.get("kind") == "call" and i["reason"] == "ambiguous" for i in graph["issues"]))

    def test_file_selection_does_not_load_a_sibling_gradle_project(self):
        self.pom(root="backend/")
        self.example("backend/src/main/java/demo/")
        self.write("other/settings.gradle", """throw new RuntimeException("not selected")""")
        self.assertEqual(self.invoke(status=2)["code"], "workspace_trust_required")
        graph = self.invoke("--file", "backend/src/main/java/demo/Run.java")
        self.assertEqual(graph["issues"], [])
        self.assertEqual(sum(r["kind"] == "call" for r in graph["relations"]), 1)
        self.assertEqual(self.invoke("--file", "backend/pom.xml", status=2)["code"], "invalid_request")

    def test_release_boundaries_and_invalid_project_environment(self):
        self.write("app/pom.xml", """<project><modelVersion>4.0.0</modelVersion>
            <groupId>example</groupId><artifactId>app</artifactId><version>1</version>
            <properties><maven.compiler.release>8</maven.compiler.release></properties></project>""")
        self.write("app/src/main/java/App.java", """class App {
    boolean check(String s, int count) { return s.isBlank() && count > 0; }
}""")
        graph = self.invoke()
        self.assertFalse(any(r["kind"] == "call" for r in graph["relations"]))
        self.assertTrue(any(i.get("kind") == "call" for i in graph["issues"]))
        self.assertTrue(any(r.get("semantic") == "code.has_type" and
                            graph["objects"][r["targetId"]]["name"] == "int" for r in graph["relations"]))
        self.write("codegraph.json", '{"projects":[{"root":"app","environment":{"trustWorkspace":"true"}}]}')
        self.assertEqual(self.invoke(status=2)["code"], "invalid_configuration")
        self.write("codegraph.json", '{"projects":[{"root":"app","environment":{"localRepository":"missing"}}]}')
        self.assertEqual(self.invoke(status=1)["code"], "analysis_failed")

    def test_mixed_go_and_java_build_with_partial_context(self):
        self.write("go.mod", "module example.org/mixed\n\ngo 1.23.0\n")
        self.write("run.go", "package demo\nfunc Run() { Save() }\nfunc Save() {}\n")
        self.pom(root="app/", body="""<dependencies><dependency><groupId>not.cached</groupId>
            <artifactId>unused</artifactId><version>1</version></dependency></dependencies>""")
        self.example("app/src/main/java/demo/")
        graph = self.invoke("--file", "run.go", "--file", "app/src/main/java/demo/Run.java")
        names = [graph["objects"][r["targetId"]]["name"] for r in graph["relations"] if r["kind"] == "call"]
        self.assertCountEqual(names, ["save", "Save"])
        issue, = graph["issues"]
        self.assertEqual((issue["coverage"], issue["project"]["root"]), ("partial", "app"))
        self.assertNotIn(str(self.root), json.dumps(graph))

    def test_constructor_and_invalid_arguments_do_not_use_recovered_overloads(self):
        self.pom()
        self.write("src/main/java/Bad.java", """class Bad {
    Bad(Integer n) {} Bad(String s) {}
    void send(Integer n) {} void send(String s) {}
    void ok() {}
    void run() {
        new Bad(null);
        send(missing);
        send(unknown());
        ok();
    }
}
""")
        graph = self.invoke()
        self.assertEqual([graph["objects"][r["targetId"]]["name"]
                          for r in graph["relations"] if r["kind"] == "call"], ["ok"])
        faults = {tuple(i["site"]["start"]): i["reason"] for i in graph["issues"] if i.get("kind") == "call"}
        self.assertEqual(faults, {(5, 12): "ambiguous", (6, 8): "unresolved",
                                  (7, 8): "unresolved", (7, 13): "unresolved"})

    def test_invalid_maven_sibling_does_not_hide_a_valid_project(self):
        self.pom(root="good/")
        self.example("good/src/main/java/demo/")
        self.write("bad/pom.xml", "<not-xml")
        selection = self.invoke("--file", "good/src/main/java/demo/Run.java")
        self.assertEqual(selection["issues"], [])
        graph = self.invoke()
        self.assertEqual(sum(r["kind"] == "call" for r in graph["relations"]), 1)
        issue, = graph["issues"]
        self.assertEqual((issue["coverage"], issue["project"]["root"]), ("none", "bad"))

    def test_static_import_targets_same_symbol_as_call(self):
        self.pom()
        self.write("src/main/java/lib/Util.java",
                   "package lib; public class Util { public static void work() {} }")
        self.write("src/main/java/App.java",
                   "import static lib.Util.work; class App { void run() { work(); } }")
        graph = self.invoke("--file", "src/main/java/App.java")
        self.assertEqual(graph["issues"], [])
        imp, = [r for r in graph["relations"] if r.get("semantic") == "code.imports"]
        call, = [r for r in graph["relations"] if r["kind"] == "call"]
        self.assertEqual(imp["targetId"], call["targetId"])
        self.assertEqual(imp["site"]["start"], [0, 23])

    def test_unicode_escape_preserves_physical_name_span(self):
        self.pom()
        self.write("src/main/java/Names.java", "class Names {\n"
                   "    void \\u0066oo() \\u007b}\n"
                   "    void run() { \\uu0066oo(); }\n}\n")
        graph = self.invoke()
        self.assertEqual(graph["issues"], [])
        call, = [r for r in graph["relations"] if r["kind"] == "call"]
        obj = graph["objects"][call["targetId"]]
        self.assertEqual(obj["name"], "foo")
        d, = obj["declarations"]
        self.assertEqual((d["start"], d["end"]), ([1, 9], [1, 17]))
        self.assertEqual((call["site"]["start"], call["site"]["end"]), ([2, 17], [2, 26]))

    def test_reactor_shares_implicit_members_and_resolves_environment_per_root(self):
        body = """<packaging>pom</packaging><modules><module>api</module><module>first</module>
                    <module>second</module></modules>"""
        self.pom("parent", body=body)
        self.pom("api", "api/")
        self.write("api/src/main/java/lib/Api.java", "package lib; public class Api {}")
        for client in ("first", "second"):
            self.pom(client, client + "/", """<dependencies><dependency>
                     <groupId>example</groupId><artifactId>api</artifactId><version>1</version>
                     </dependency></dependencies>""")
            self.write(client + "/src/main/java/Run.java", "class Run { void run() { new lib.Api(); } }")
        graph = self.invoke()
        calls = [r["targetId"] for r in graph["relations"] if r["kind"] == "call"]
        self.assertEqual(len(calls), 2)
        self.assertEqual(len(set(calls)), 1)
        self.assertEqual(graph["objects"][calls[0]]["origin"], "implicit")
        self.write("repo/data", "")
        self.write("api/repo/data", "")
        self.write("codegraph.json", json.dumps({"projects": [
            {"root": root, "environment": {"localRepository": "repo"}} for root in (".", "api")]}))
        self.assertEqual(self.invoke(status=2)["code"], "invalid_configuration")

    @unittest.skipUnless(os.getenv("GRADLE_HOME"), "requires a local Gradle installation")
    def test_gradle_plan_checks_actual_membership_and_diagnostics(self):
        self.write("settings.gradle", "rootProject.name = 'example'\ninclude 'api', 'aggregate'\n")
        self.write("api/build.gradle", """plugins { id 'java' }
dependencies { implementation 'not.cached:unused:1' }
""")
        self.example("api/src/main/java/demo/")
        self.write("detached/build.gradle", "plugins { id 'java' }\n")
        self.write("aggregate/build.gradle", "description = 'non-Java aggregator'\n")
        projects = [{"language": "java", "root": root, "projectFile": marker} for root, marker in
                    ((".", "settings.gradle"), ("api", "build.gradle"), ("detached", "build.gradle"),
                     ("aggregate", "build.gradle"))]
        request = dict(protocol=1, operation="plan", projectRoot=str(self.root),
                       projects=projects, trustWorkspace=True)
        plan = self.invoke(payload=request)
        self.assertEqual([job["projectIndex"] for job in plan["jobs"]], [0, 2])
        self.write("codegraph.json", json.dumps({"projects": [projects[0]]}))
        graph = self.invoke("--trust-workspace")
        issue, = [i for i in graph["issues"] if "coverage" in i]
        self.assertEqual((issue["project"]["root"], issue["project"]["projectFile"], issue["coverage"]),
                         ("api", "build.gradle", "partial"))

    def test_bad_source_is_not_a_successful_empty_project(self):
        self.pom()
        self.write("src/main/java/Bad.java", "this is not Java")
        self.assertEqual(self.invoke(status=1)["code"], "analysis_failed")
        self.write("src/main/java/Good.java", "class Good {}")
        graph = self.invoke()
        self.assertTrue(any(o["name"] == "Good" for o in graph["objects"].values()))
        self.assertTrue(any(i.get("stage") == "analysis" and i["coverage"] == "declarations"
                            for i in graph["issues"]))

    def test_unavailable_overload_type_in_another_file_cannot_bind_calls(self):
        self.pom()
        file = "src/main/java/p/Caller.java"
        self.write(file, "package p; class Caller {void run(B b){ b.send(1); b.send(true); b.ok(); }}")
        self.write("src/main/java/p/B.java",
                   "package p; class B {void send(Missing x) {} void send(Integer y) {} void ok() {}}")
        for flags in ((), ("--file", file)):
            graph = self.invoke(*flags)
            self.assertEqual([graph["objects"][r["targetId"]]["name"]
                              for r in graph["relations"] if r["kind"] == "call"], ["ok"])
            self.assertEqual(len([i for i in graph["issues"] if i.get("kind") == "call"]), 2)

    def test_static_import_omits_hidden_members_and_keeps_distinct_overloads(self):
        self.pom()
        self.write("src/main/java/p/Base.java", """package p; public class Base {
    public static void work() {}
    public static void work(int n) {}
}""")
        self.write("src/main/java/p/B.java", "package p; public class B extends Base { public static void work() {} }")
        self.write("src/main/java/App.java", "import static p.B.work; class App { void run() { work(); } }")
        graph = self.invoke("--file", "src/main/java/App.java")
        imports = [graph["objects"][r["targetId"]] for r in graph["relations"] if r.get("semantic") == "code.imports"]
        self.assertCountEqual([(graph["objects"][o["parentId"]]["name"], o["signature"]) for o in imports],
                              [("B", "work()"), ("Base", "work(int)")])

    def test_unresolved_lambda_body_does_not_erase_outer_call(self):
        self.pom()
        self.write("src/main/java/A.java", """class A {
    void schedule(Runnable r) {}
    void schedule(int i) {}
    void run() { schedule(() -> missing()); schedule((Runnable) () -> missing()); }
}""")
        graph = self.invoke()
        calls = [graph["objects"][r["targetId"]]["name"] for r in graph["relations"] if r["kind"] == "call"]
        self.assertEqual(calls, ["schedule", "schedule"])
        self.assertEqual([graph["objects"][i["sourceId"]]["kind"] for i in graph["issues"]
                          if i.get("kind") == "call"], ["lambda", "lambda"])

    def test_erroneous_lambda_cannot_decide_an_overload(self):
        self.pom()
        self.write("src/main/java/A.java", """class A {
    void schedule(Runnable r) {}
    void schedule(java.util.function.Supplier<String> s) {}
    void run() { schedule(() -> missing()); schedule((Runnable) () -> missing()); }
}""")
        graph = self.invoke()
        call, = [r for r in graph["relations"] if r["kind"] == "call"]
        self.assertEqual(graph["objects"][call["targetId"]]["signature"], "schedule(java.lang.Runnable)")
        self.assertEqual(call["site"]["start"], [3, 44])
        self.assertTrue(any(i.get("kind") == "call" and i["site"]["start"] == [3, 17]
                            for i in graph["issues"]))

    def test_invalid_child_environment_is_isolated_from_unrelated_build(self):
        self.pom("parent", "reactor/", "<packaging>pom</packaging><modules><module>child</module></modules>")
        self.pom("child", "reactor/child/")
        self.pom("healthy", "healthy/")
        self.example("healthy/src/main/java/demo/")
        self.write("codegraph.json", json.dumps({"projects": [
            {"root": "reactor"}, {"root": "reactor/child", "environment": {"localRepository": "absent"}},
            {"root": "healthy"}]}))
        graph = self.invoke()
        self.assertEqual(sum(r["kind"] == "call" for r in graph["relations"]), 1)
        self.assertTrue(any(i["stage"] == "environment" and i["coverage"] == "none"
                            and i["project"]["root"].startswith("reactor") for i in graph["issues"]))

    def test_conflicting_module_environments_are_order_independent(self):
        self.pom("parent", body="<packaging>pom</packaging><modules><module>a</module><module>b</module></modules>")
        self.pom("a", "a/")
        self.pom("b", "b/")
        self.write("repo/data", "")
        self.write("b/repo/data", "")
        for order in [(".", "a", "b"), ("b", "a", ".")]:
            self.write("codegraph.json", json.dumps({"projects": [
                {"root": p, "environment": {"localRepository": "repo"}} for p in order]}))
            self.assertEqual(self.invoke(status=2)["code"], "invalid_configuration")

    def test_missing_generic_bounds_do_not_bind_and_recursive_bounds_terminate(self):
        self.pom()
        self.write("src/main/java/B.java", """class B {
    <T extends Missing> void send(T x) {}
    void send(Integer x) {}
    <T extends Comparable<T>> void ok(T t) {}
}""")
        self.write("src/main/java/A.java", 'class A { void run(B b) { b.send(true); b.send("n"); b.ok(3); } }')
        graph = self.invoke("--file", "src/main/java/A.java")
        self.assertEqual([graph["objects"][r["targetId"]]["name"]
                          for r in graph["relations"] if r["kind"] == "call"], ["ok"])
        self.assertEqual(len([i for i in graph["issues"] if i.get("kind") == "call"]), 2)

    def test_broken_lambda_considers_inherited_and_imported_overloads(self):
        self.pom()
        self.write("src/main/java/p/Base.java", """package p;
public class Base { public void schedule(java.util.function.Supplier<String> r) {} }""")
        self.write("src/main/java/p/Derived.java", """package p;
class Derived extends Base {
    void schedule(Runnable r) {}
    void run() { schedule(() -> missing()); }
}""")
        for name, param in (("First", "java.util.function.Supplier<String>"), ("Second", "Runnable")):
            self.write(f"src/main/java/p/{name}.java",
                       f"package p; public class {name} {{ public static void schedule({param} r) {{}} }}")
        self.write("src/main/java/p/Caller.java", """package p;
import static p.First.schedule;
import static p.Second.schedule;
class Caller { void run(){ schedule(() -> missing()); } }""")
        graph = self.invoke()
        self.assertEqual([r for r in graph["relations"] if r["kind"] == "call"], [])
        failures = [i for i in graph["issues"] if i.get("kind") == "call" and
                    graph["objects"][i["sourceId"]]["name"] == "run"]
        self.assertCountEqual([i["site"]["file"] for i in failures],
                              ["src/main/java/p/Derived.java", "src/main/java/p/Caller.java"])
