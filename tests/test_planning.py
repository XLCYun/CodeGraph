"""The analyzer owns project semantics. Exercise the wire format as an external caller."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

from test_contract import ROOT, read
from jsonschema import Draft202012Validator


class GoPlanningTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        if "CODEGRAPH_BIN" not in os.environ:
            subprocess.run(["go", "run", "./tools/build", "-analyzer-only"], cwd=ROOT, check=True,
                           stdout=subprocess.DEVNULL)

    def test_workspace_owns_its_members_and_routes_selected_files(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            (root / "config").mkdir()
            (root / "config/go.work").write_text("go 1.23.0\nuse ../service\n")
            for name in ("service", "other"):
                (root / name).mkdir()
                (root / name / "go.mod").write_text(f"module example.org/{name}\ngo 1.23.0\n")
                (root / name / "run.go").write_text("package demo\n")
            payload = {"protocol": 1, "operation": "plan", "projectRoot": str(root),
                       "projects": [{"root": name, "language": "go", "projectFile": marker}
                                    for name, marker in [("other", "go.mod"), ("service", "go.mod"),
                                                         ("config", "go.work")]],
                       "files": ["service/run.go"]}
            program = Path(os.environ.get("CODEGRAPH_BIN", ROOT / "bin")) / (
                "codegraph-go.exe" if os.name == "nt" else "codegraph-go")
            Draft202012Validator(read("schema/protocol/request.schema.json")).validate(payload)
            proc = subprocess.run([program], input=json.dumps(payload), text=True,
                                  capture_output=True, timeout=15)
            self.assertEqual(proc.returncode, 0, proc.stderr)
            Draft202012Validator(read("schema/protocol/plan.schema.json")).validate(json.loads(proc.stdout))
            self.assertEqual(json.loads(proc.stdout), {"protocol": 1, "jobs": [
                {"projectIndex": 2, "files": ["service/run.go"]}]})
