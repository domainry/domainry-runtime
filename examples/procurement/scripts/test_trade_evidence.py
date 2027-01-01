"""Exercise the evidence failure paths independently of browser availability."""
import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from trade_evidence import digest, record, revision


class EvidenceTest(unittest.TestCase):
    def test_archive_uses_exact_files_without_guessing_an_enclosing_git_revision(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            source = root / "go.mod"
            source.write_text("module domainry.local/trade\n")
            identity = root / "trade-project.json"
            with self.assertRaisesRegex(RuntimeError, "missing standalone"):
                revision(root)
            files = {"go.mod": digest(source)}
            identity.write_text(json.dumps({"module": "domainry.local/trade",
                                            "runtime_version": "v1.2.3", "files": files}))
            (root / ".artifacts").mkdir()
            (root / ".artifacts/private").write_text("never archive")
            with patch("trade_evidence.subprocess.run", side_effect=AssertionError("unrelated git checkout")):
                self.assertEqual(revision(root), {"project_sha256": digest(identity),
                                                  "runtime_version": "v1.2.3", "workspace_sha256": files})
            extra = root / "untracked.go"
            extra.write_text("package unexpected")
            with self.assertRaisesRegex(RuntimeError, "untracked.go"):
                revision(root)
            extra.unlink()
            source.write_text("different dependency")
            with self.assertRaisesRegex(RuntimeError, "go.mod"):
                revision(root)
            source.unlink()
            with self.assertRaisesRegex(RuntimeError, "missing trade project"):
                revision(root)
            source.symlink_to(identity)
            with self.assertRaisesRegex(RuntimeError, "go.mod"):
                revision(root)

    def test_failed_verification_does_not_publish_success(self):
        for reason in ("browser", "build", "workspace", "report"):
            with self.subTest(reason=reason), tempfile.TemporaryDirectory() as tmp:
                directory = Path(tmp) / "runs"
                revisions = ["same", "changed" if reason == "workspace" else "same"]
                with patch("trade_evidence.revision", side_effect=revisions), self.assertRaises(RuntimeError):
                    with record(directory, "batch", "test") as run:
                        run["phase"] = "restart"
                        if reason == "browser":
                            raise RuntimeError("private details")
                        run["initial_build"] = "v1"
                        run["restart_build"] = "v2" if reason == "build" else "v1"
                        run["before_restart"] = {"available": 1}
                        run["after_restart"] = {"available": 0 if reason == "report" else 1}
                saved = (directory / "trade-check-batch.json").read_text()
                self.assertNotIn("private details", saved)
                report = json.loads(saved)
                self.assertEqual((report["phase"], report["outcome"]), ("restart", "failed"))
                self.assertIsNone(report["independent_acceptance"])
                self.assertIsNone(report["cost"])
                with self.assertRaises(FileExistsError):
                    with record(directory, "batch", "test"):
                        self.fail("an existing check must not be replaced")
