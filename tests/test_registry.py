"""Process-level acceptance for a third-party pack with no Go dependencies."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import tarfile
import subprocess
import tempfile
import unittest

from test_contract import ROOT, read, unique_keys
from jsonschema import Draft202012Validator


@unittest.skipIf(os.name == "nt", "uses a POSIX script as the independent test executable")
class RegistryTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        scratch = tempfile.TemporaryDirectory()
        cls.addClassCleanup(scratch.cleanup)
        cls.scratch = Path(scratch.name).resolve()
        cls.tools = cls.scratch / "bin"
        cls.dist = cls.scratch / "dist"
        cls.builder = cls.scratch / "build"
        subprocess.run(["go", "build", "-o", cls.builder, "./tools/build"], cwd=ROOT, check=True)
        subprocess.run([cls.builder, "-analyzer-only", "-bin", cls.tools, "-out", cls.dist],
                       cwd=ROOT, check=True)
        cls.registry = json.loads((cls.dist / "registry.json").read_text())
        cls.cli = cls.tools / "codegraph"
        if cls.cli.exists():
            raise AssertionError("analyzer build must not build the CLI")
        cls.sample = ROOT / "tests/fixtures/codegraph-sample.py"
        archive = cls.dist / "sample.tar.gz"
        with tarfile.open(archive, "w:gz") as tar:
            tar.add(cls.sample, arcname="codegraph-sample")
        cls.spec = {"id": "sample", "languages": ["sample"], "version": "2.0.0",
                    "markers": ["sample.project", "active.project"],
                    "trustRequiredFor": ["active.project"], "suffixes": [".sample"],
                    "binarySha256": hashlib.sha256(cls.sample.read_bytes()).hexdigest(),
                    "archiveSha256": hashlib.sha256(archive.read_bytes()).hexdigest()}
        cls.registry["packs"].append(cls.spec)
        cls.manifest = cls.scratch / "trusted.json"
        cls.manifest.write_text(json.dumps(cls.registry))
        # Build from a source tree with no analyzer implementation.
        cls.source = cls.scratch / "cli-src"
        for name in ("cmd/codegraph", "internal", "schema"):
            shutil.copytree(ROOT / name, cls.source / name)
        for name in ("go.mod", "go.sum"):
            shutil.copy(ROOT / name, cls.source)
        subprocess.run([cls.builder, "-cli-only", "-registry", cls.manifest, "-bin", cls.tools],
                       cwd=cls.source, check=True)

    def test_independent_build(self):
        self.assertEqual(len(self.registry["packs"]), 2)
        spec = self.registry["packs"][0]
        entry = self.tools / ("codegraph-" + spec["id"])
        self.assertEqual(hashlib.sha256(entry.read_bytes()).hexdigest(), spec["binarySha256"])
        dep = subprocess.check_output(["go", "list", "-deps", "./cmd/codegraph"], cwd=ROOT, text=True)
        for path in ("/internal/goproject", "/internal/goanalyzer", "/analyzers/", "golang.org/x/tools/", "golang.org/x/mod/"):
            self.assertNotIn(path, dep)

    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name).resolve()
        self.home = self.root / "home"
        self.home.mkdir()
        self.env = {**os.environ, "HOME": str(self.home), "XDG_CACHE_HOME": str(self.home),
                    "LOCALAPPDATA": str(self.home)}
        cache = self.home / "Library/Caches" if self.registry["platform"].startswith("darwin_") else self.home
        self.cached = (cache / "codegraph/analyzers/sample" / self.spec["version"]
                       / self.registry["platform"] / self.spec["binarySha256"] / "codegraph-sample")
        self.cached.parent.mkdir(parents=True)
        shutil.copy(self.sample, self.cached)
        self.cached.chmod(0o700)
        self.project = self.root / "project"
        go = self.project / "app"
        go.mkdir(parents=True)
        (self.project / "go.work").write_text("go 1.23.0\nuse ./app\n")
        (go / "go.mod").write_text("module example.org/app\ngo 1.23.0\n")
        (go / "run.go").write_text("package demo\nfunc Run(){ Save() }\n")
        (go / "save.go").write_text("package demo\nfunc Save(){ Next() }\nfunc Next(){}\n")
        self.marker = self.add_project("nested")

    def add_project(self, name):
        folder = self.project / name
        folder.mkdir()
        marker = folder / "sample.project"
        marker.write_text("")
        (folder / "run.sample").write_text("Main s.Save()")
        return marker

    def build(self, *args, status=0):
        p = subprocess.run([self.cli, "build", self.project, "--offline", *args], env=self.env,
                           text=True, capture_output=True, timeout=40)
        self.assertEqual(p.returncode, status, p.stderr or p.stdout)
        self.assertFalse(p.stdout if status else p.stderr)
        data = json.loads(p.stderr if status else p.stdout, object_pairs_hook=unique_keys)
        name = "build-error" if status else "codegraph"
        Draft202012Validator(read(f"schema/{name}.schema.json")).validate(data)
        return data

    def test_workspace_trust_is_per_invocation_and_precedes_installation(self):
        self.marker.rename(self.marker.with_name("active.project"))
        self.cached.unlink()
        self.assertEqual(self.build("--file", "app/run.go")["issues"], [])
        for flags, code, status in [((), "workspace_trust_required", 2),
                                    (("--trust-workspace", "--file", "nested/run.sample"), "analysis_failed", 1),
                                    ((), "workspace_trust_required", 2)]:
            self.assertEqual(self.build(*flags, status=status)["code"], code)
        (self.project / "codegraph.json").write_text('{"trustWorkspace":true}')
        self.assertEqual(self.build(status=2)["code"], "invalid_configuration")

    def test_mixed_discovery_and_local_ids(self):
        self.add_project("another")
        graph = self.build()
        objects = graph["objects"]
        self.assertCountEqual([o["name"] for o in objects.values() if o["language"] == "sample"],
                              ["s", "Save", "Main"] * 2)
        self.assertEqual(len(graph["issues"]), 2)
        self.assertEqual(sum(r["kind"] == "call" for r in graph["relations"]), 4)
        for issue in graph["issues"]:
            self.assertEqual(issue["site"]["file"], objects[issue["sourceId"]]["declarations"][0]["file"])
        for r in graph["relations"]:
            src = objects[r["sourceId"]]
            self.assertEqual(src["language"], objects[r["targetId"]]["language"])
            if src["language"] == "sample":
                self.assertEqual(objects[r["receiverId"]]["parentId"], r["sourceId"])
                self.assertEqual(src["declarations"][0]["file"], r["site"]["file"])

    def test_mixed_files_preserve_direct_declarations(self):
        self.add_project("ignored")
        graph = self.build("--file", "app/run.go", "--file", "nested/run.sample")
        self.assertCountEqual([r["site"]["file"] for r in graph["relations"] if r["kind"] == "call"],
                              ["app/run.go", "nested/run.sample"])
        self.assertFalse(any(o["name"] == "Next" for o in graph["objects"].values()))
        save, = [o for o in graph["objects"].values() if o["name"] == "Save" and o["language"] == "go"]
        self.assertTrue(save["extensions"]["code.declaration_only"])
        self.assertEqual(save["declarations"][0]["file"], "app/save.go")
        self.assertEqual(len(graph["issues"]), 1)

    def test_missing_pack_does_not_hide_healthy_projects(self):
        self.cached.unlink()
        graph = self.build()
        self.assertEqual({o["language"] for o in graph["objects"].values()}, {"go"})
        issue, = graph["issues"]
        self.assertEqual((issue["project"]["root"], issue["project"]["language"], issue["stage"],
                          issue["reason"], issue["coverage"]),
                         ("nested", "sample", "environment", "missing_context", "none"))
        self.assertEqual(self.build("--file", "nested/run.sample", status=1)["code"], "analysis_failed")

    def test_empty_project_is_distinct_from_no_coverage(self):
        only_sample = ("--file", "nested/run.sample")
        self.marker.write_text("empty")
        self.assertEqual(self.build(*only_sample), {"objects": {}, "relations": [], "issues": []})
        self.marker.write_text("no-coverage")
        self.assertEqual(self.build(*only_sample, status=1)["code"], "analysis_failed")
        graph = self.build()
        self.assertEqual({o["language"] for o in graph["objects"].values()}, {"go"})
        issue, = graph["issues"]
        self.assertEqual((issue["project"]["root"], issue["coverage"]), ("nested", "none"))
        self.add_project("another").write_text("no-coverage")
        self.assertEqual(self.build(*only_sample, "--file", "another/run.sample", status=1)["code"],
                         "analysis_failed")

    def test_tampering_is_fatal_only_for_requested_packs(self):
        self.cached.write_bytes(b"tampered")
        self.assertEqual(self.build("--file", "app/run.go")["issues"], [])
        self.assertEqual(self.build(status=1)["code"], "analysis_failed")

    def test_missing_planner_does_not_blame_unselected_projects(self):
        self.add_project("ignored")
        self.cached.unlink()
        graph = self.build("--file", "app/run.go", "--file", "nested/run.sample")
        issue, = graph["issues"]
        self.assertEqual(issue["project"], {"root": ".", "language": "sample"})
        self.assertEqual((issue["stage"], issue["coverage"]), ("environment", "none"))

    def test_invalid_plans_cannot_widen_or_drop_selections(self):
        for mode in ("full", "extra", "duplicate", "bad-index", "bad-graph", "oversized"):
            with self.subTest(mode=mode):
                self.marker.write_text(mode)
                result = self.build("--file", "app/run.go", "--file", "nested/run.sample", status=1)
                self.assertEqual(result["code"], "invalid_graph")

    def test_integer_plan_fields_accept_equivalent_json_numbers(self):
        self.marker.write_text("decimal")
        graph = self.build("--file", "nested/run.sample")
        self.assertEqual(len(graph["objects"]), 3)

    def test_unrepresentable_project_roots_cannot_become_diagnostics(self):
        self.cached.unlink()
        for name in ("C:other", "x\\y", " "):
            with self.subTest(name=name):
                marker = self.add_project(name)
                self.assertEqual(self.build(status=2)["code"], "invalid_configuration")
                marker.unlink()

    def test_build_system_resolves_ambiguous_candidates(self):
        (self.project / "sample.project").touch()
        config = self.project / "codegraph.json"
        config.write_text('{"projects":[{"root":"."}]}')
        self.assertEqual(self.build(status=2)["code"], "invalid_configuration")
        config.write_text('{"projects":[{"root":".","buildSystem":"go"}]}')
        self.assertEqual({o["language"] for o in self.build()["objects"].values()}, {"go"})
        config.write_text('{"projects":[{"root":".","buildSystem":"unknown"}]}')
        self.assertEqual(self.build(status=2)["code"], "invalid_configuration")

    def test_planning_and_project_failures_are_isolated(self):
        for mode, stage in [("no-plan", "discovery"), ("fail", "analysis")]:
            with self.subTest(mode=mode):
                self.marker.write_text(mode)
                graph = self.build()
                self.assertTrue(any(o["name"] == "Run" for o in graph["objects"].values()))
                issue, = graph["issues"]
                self.assertEqual((issue["project"]["root"], issue["coverage"], issue["stage"]),
                                 ("nested", "none", stage))
                error = self.build("--file", "nested/run.sample", status=1)
                for result in (issue, error):
                    self.assertNotIn(str(self.project), result["message"])
                    self.assertNotIn("secret-value", result["message"])

    def test_explicit_configuration_isolates_language_and_environment(self):
        config = self.project / "codegraph.json"
        config.write_text(json.dumps({"projects": [
            {"root": "nested", "language": "sample", "environment": {"sampleRuntime": "demo"}}
        ]}))
        graph = self.build()
        self.assertEqual({o["language"] for o in graph["objects"].values()}, {"sample"})
        config.write_text('{"projects":[{"root":"nested","language":"go"}]}')
        self.assertEqual(self.build(status=2)["code"], "invalid_configuration")

    def test_normalized_candidates_are_unique_before_planning_or_installation(self):
        (self.project / "link").symlink_to(self.marker.parent, target_is_directory=True)
        projects = [{"root": "."}, {"root": "nested"}, {"root": "nested", "language": "sample"},
                    {"root": "link", "projectFile": "sample.project", "environment": {}}]
        config = self.project / "codegraph.json"
        config.write_text(json.dumps({"projects": projects}))
        graph = self.build()
        self.assertEqual(sum(o["name"] == "Main" for o in graph["objects"].values()), 1)
        self.cached.unlink()
        issue, = self.build()["issues"]
        self.assertEqual(issue["project"]["root"], "nested")
        config.write_text(json.dumps({"projects": [projects[1], projects[1]]}))
        self.assertEqual(self.build(status=2)["code"], "invalid_configuration")

    def test_successful_graph_diagnostics_keep_structure_without_child_secrets(self):
        self.marker.write_text("private-message")
        self.env["TMPDIR"] = str(self.home)
        sample = {"root": "nested", "environment": {"sampleRuntime": "${TMPDIR}"}}
        for projects in ([sample], [sample, {"root": "."}]):
            with self.subTest(count=len(projects)):
                (self.project / "codegraph.json").write_text(json.dumps({"projects": projects}))
                graph = self.build()
                issue, = graph["issues"]
                self.assertEqual(issue["reason"], "unresolved")
                self.assertEqual(issue["site"]["file"], "nested/run.sample")
                self.assertIn(issue["sourceId"], graph["objects"])
                for value in (self.project, self.home, "secret-value"):
                    self.assertNotIn(str(value), issue["message"])

    def test_builder_rejects_untrusted_or_inconsistent_metadata(self):
        digest = self.spec["binarySha256"]
        go = self.registry["packs"][0]
        for change in ({"platform": "other_cpu"}, {"protocol": 99},
                       {"packs": [self.spec, self.spec]},
                       {"packs": [{**self.spec, "binarySha256": "not-a-digest"}]},
                       {"packs": [{**self.spec, "id": "../other"}]},
                       {"packs": [{**self.spec, "buildSystems": {"sample": ["other.project"]}}]},
                       {"packs": [{**self.spec, "executable": "project-script"}]},
                       {"packs": [{**self.spec, "resources": {"../helper": digest}}]},
                       {"packs": [{**self.spec, "resources": {"codegraph-sample": digest}}]},
                       {"packs": [go, {**self.spec, "resources": {"codegraph-go": digest}}]},
                       {"packs": [{**go, "resources": {"shared/go": digest}},
                                  {**self.spec, "resources": {"SHARED/lib": digest}}]}):
            with self.subTest(change=change):
                registry = self.root / "invalid.json"
                registry.write_text(json.dumps({**self.registry, **change}))
                result = subprocess.run([self.builder, "-cli-only", "-registry", registry,
                                         "-bin", self.root / "bin"], cwd=self.source, text=True,
                                        capture_output=True, timeout=20)
                self.assertNotEqual(result.returncode, 0)
                self.assertFalse((self.root / "bin/codegraph").exists())
