import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

from reliability_checks import check_results, execute, recovery_drills, selected_tests


class ReliabilityChecksTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.log = self.root / "evidence.log"

    def test_uses_actual_go_selection_and_rejects_empty_or_partial_groups(self):
        (self.root / "go.mod").write_text("module example.com/probe\n\ngo 1.24\n")
        (self.root / "probe_test.go").write_text(
            'package probe\nimport "testing"\nfunc TestInventory(t *testing.T) {}\n'
        )
        execute = subprocess.check_output
        with patch("reliability_checks.subprocess.check_output",
                   side_effect=lambda *args, **kwargs: execute(
                       *args, cwd=self.root, stderr=subprocess.PIPE, **kwargs)):
            self.assertEqual(selected_tests(["."]), {("example.com/probe", "TestInventory")})
            with self.assertRaisesRegex(ValueError, "no tests"):
                selected_tests([".", "-run", "^TestMissing$"])
            with self.assertRaisesRegex(ValueError, "TestMissing"):
                selected_tests([".", "-run", "^(TestInventory|TestMissing)$"])
            with self.assertRaises(subprocess.CalledProcessError):
                selected_tests(["./missing"])

    def test_execution_requires_a_passing_top_level_test(self):
        def run(args, stdout):
            stdout.write(json.dumps({"Action": "start", "Package": "orders"}) + "\n")
            stdout.write(json.dumps({"Action": "pass", "Package": "orders", "Test": "TestOne"}) + "\n")
            stdout.write(json.dumps({"Action": "skip", "Package": "orders", "Test": "TestTwo"}) + "\n")
            return subprocess.CompletedProcess(args, 0)
        with patch("reliability_checks.subprocess.run", side_effect=run):
            self.assertEqual(execute(self.log, ["./orders"]), {"passed": 1, "skipped": 1})
            with self.assertRaisesRegex(ValueError, "required tests skipped"):
                execute(self.log, ["./orders", "-run", "Test"])

    def test_subtests_do_not_inflate_counts_and_skips_are_not_passes(self):
        events = [
            {"Action": "start", "Package": "orders"},
            {"Action": "pass", "Package": "orders", "Test": "TestOne/case"},
            {"Action": "skip", "Package": "orders", "Test": "TestTwo"},
        ]
        def write_events():
            self.log.write_text("".join(json.dumps(event) + "\n" for event in events))
        write_events()
        with self.assertRaisesRegex(ValueError, "no passing tests"):
            check_results(self.log)
        events.append({"Action": "pass", "Package": "orders", "Test": "TestOne"})
        write_events()
        self.assertEqual(check_results(self.log), {"passed": 1, "skipped": 1})
        with self.assertRaisesRegex(ValueError, "required tests skipped"):
            check_results(self.log, require_all=True)
        events.append({"Action": "start", "Package": "empty"})
        write_events()
        with self.assertRaisesRegex(ValueError, "empty"):
            check_results(self.log)

    def test_only_current_drills_with_verified_engines_and_timings_count(self):
        folder = self.root / "disaster-recovery"
        folder.mkdir()
        for engine in ("sqlite", "postgres", "mysql"):
            path = folder / f"runtime-dr-{engine}.json"
            item = {
                "engine": engine, "backup_id": "backup", "actual_rpo_seconds": 0, "actual_rto_seconds": 2,
                "checks": dict.fromkeys(["checksum", "schema", "critical_tables", "tenant_counts",
                                         "outbox", "leases", "idempotency_receipts",
                                         "no_duplicate_terminal_effect"], True),
            }
            path.write_text(json.dumps(item))
        self.assertEqual(len(recovery_drills(self.root, "drill")), 3)
        self.assertEqual(recovery_drills(self.root, "deterministic"), [])
        for invalid in ({"engine": "sqlite"}, {"checks": {}}, {"actual_rpo_seconds": -1},
                        {"actual_rto_seconds": False}, {"checks": {**item["checks"], "leases": False}}):
            path.write_text(json.dumps({**item, **invalid}))
            with self.assertRaises(ValueError):
                recovery_drills(self.root, "all")
        path.unlink()
        with self.assertRaises(FileNotFoundError):
            recovery_drills(self.root, "drill")
