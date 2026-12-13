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
