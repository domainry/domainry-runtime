import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from reliability_checks import check_results, execute, recovery_drills, runtime_revision, selected_tests, sqlite_load


class ReliabilityChecksTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.log = self.root / "evidence.log"

    def test_revision_binds_untracked_go_sources_and_dependencies(self):
        (self.root / "go.mod").write_text("module example.com/runtime")
        (self.root / "go.sum").touch()
        folder = self.root / "runtime"
        folder.mkdir()
        with patch("reliability_checks.subprocess.check_output", return_value="commit"):
            original = runtime_revision(self.root)
            self.log.write_text("test output")
            self.assertEqual(original, runtime_revision(self.root))
            (folder / "queue.go").write_text("package queue")
            changed = runtime_revision(self.root)
            self.assertNotEqual(original, changed)
            (self.root / "go.sum").write_text("dependency")
            self.assertNotEqual(changed, runtime_revision(self.root))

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
            with self.assertRaises(subprocess.CalledProcessError), patch("sys.stderr.write"):
                selected_tests(["./missing"])

    def test_listing_failure_preserves_build_diagnostics(self):
        output = "\n".join(json.dumps(event) for event in [
            {"Action": "output", "Package": "ok", "Output": "TestPassed\n"},
            {"Action": "build-output", "ImportPath": "orders", "Output": "orders.go:27: unknown field\n"},
            {"Action": "build-fail", "ImportPath": "orders"},
        ])
        error = subprocess.CalledProcessError(1, ["go", "test"], output=output)
        with patch("reliability_checks.subprocess.check_output", side_effect=error), patch("sys.stderr.write") as write:
            with self.assertRaises(subprocess.CalledProcessError):
                selected_tests(["./orders"])
        messages = "".join(call.args[0] for call in write.call_args_list)
        self.assertIn("orders.go:27: unknown field", messages)
        self.assertIn("build-fail", messages)
        self.assertNotIn("TestPassed", messages)

    def test_execution_requires_a_passing_top_level_test(self):
        def run(args, stdout):
            stdout.write(json.dumps({"Action": "start", "Package": "orders"}) + "\n")
            stdout.write(json.dumps({"Action": "pass", "Package": "orders", "Test": "TestOne"}) + "\n")
            stdout.write(json.dumps({"Action": "skip", "Package": "orders", "Test": "TestTwo"}) + "\n")
            return subprocess.CompletedProcess(args, 0)
        with patch("reliability_checks.selected_tests", return_value={("orders", "TestOne"), ("orders", "TestTwo")}), \
                patch("reliability_checks.subprocess.run", side_effect=run):
            self.assertEqual(execute(self.log, ["./orders"]), {"passed": 1, "skipped": 1})
            with self.assertRaisesRegex(ValueError, "required tests skipped"):
                execute(self.log, ["./orders", "-run", "Test"])

    def test_go_skip_removes_a_test_without_a_skip_event(self):
        (self.root / "go.mod").write_text("module example.com/probe\n\ngo 1.24\n")
        (self.root / "probe_test.go").write_text(
            'package probe\nimport "testing"\nfunc TestFirst(t *testing.T) {}\nfunc TestSecond(t *testing.T) {}\n'
        )
        command = [sys.executable, "-B", str(Path(__file__).with_name("reliability_checks.py").resolve()),
                   "execute", str(self.log), "-count=1", ".", "-run", "^(TestFirst|TestSecond)$"]
        result = subprocess.run(command, cwd=self.root, capture_output=True, text=True,
                                env={**os.environ, "GOWORK": "off", "GOFLAGS": "-skip=^TestSecond$"})
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertIn("example.com/probe#TestSecond", result.stderr)
        self.assertFalse(any(event.get("Action") == "skip" for event in map(json.loads, self.log.read_text().splitlines())))

    def test_another_package_or_subtest_cannot_supply_a_missing_result(self):
        events = [
            {"Action": "pass", "Package": "orders", "Test": "TestFirst"},
            {"Action": "pass", "Package": "rules", "Test": "TestSecond"},
            {"Action": "pass", "Package": "orders", "Test": "TestSecond/case"},
        ]
        self.log.write_text("".join(json.dumps(event) + "\n" for event in events))
        with self.assertRaisesRegex(ValueError, "orders#TestSecond"):
            check_results(self.log, expected={("orders", "TestFirst"), ("orders", "TestSecond")})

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

    def test_recovery_requires_one_real_lease_and_balanced_receipts(self):
        path = self.root / "sqlite-publication.log"
        self.assertIsNone(sqlite_load(self.root, "deterministic"))
        with self.assertRaises(FileNotFoundError):
            sqlite_load(self.root, "sqlite-load")
        item = {
            "database": "modernc.org/sqlite@v1.57.0", "real_lease": True,
            "interruption": "process_kill_before_completion", "receiver": "local_idempotent_journal",
            "tenants": 9, "hot_rows": 384, "rows_per_small_tenant": 4, "messages": 416,
            "producers": 9, "recovery_slots": 8, "first_round_tenants": 9, "effects_at_kill": 13,
            "backlog_drained_ns": 50, "lease_remaining_ns": 299000000000,
            "recovery_ns": 300000000000, "duration_ns": 301000000000,
            "enqueue": {"requests": 425, "duration_ns": 40, "p50_ns": 1, "p95_ns": 3,
                        "p99_ns": 4, "errors": 0, "error_rate": 0},
            "audit": {"accepted": 416, "effects": 416, "replayed_deliveries": 1,
                      "foreign_reads_attempted": 416, "foreign_reads_returned": 0,
                      "missing_messages": 0, "duplicate_writes": 0},
        }

        def emit(report, count=1, outcome="pass"):
            marker = "restart_test.go:1: sqlite-publication-recovery "
            line = (marker + json.dumps(report) + "\n") * count
            event = {"Test": "TestSQLitePublicationRecovery",
                     "Package": "github.com/domainry/domainry-runtime/runtime/bootstrap/integrationtest/publication"}
            events = [dict(event, Action="run"), dict(event, Action="output", Output=line[:200]),
                      dict(event, Action="output", Output=line[200:]), dict(event, Action=outcome)]
            path.write_text("".join(json.dumps(e) + "\n" for e in events))

        emit(item)
        for profile in ("sqlite-load", "load", "all"):
            self.assertEqual(sqlite_load(self.root, profile), item)
        for change in ({"database": ""}, {"real_lease": False}, {"first_round_tenants": 8},
                       {"recovery_ns": 100}, {"effects_at_kill": 415}, {"enqueue": {}},
                       {"enqueue": dict(item["enqueue"], p95_ns=8)},
                       {"enqueue": dict(item["enqueue"], errors=1)},
                       {"audit": dict(item["audit"], duplicate_writes=1)},
                       {"audit": dict(item["audit"], missing_messages=1)},
                       {"audit": dict(item["audit"], foreign_reads_returned=False)},
                       {"audit": dict(item["audit"], replayed_deliveries=0)}):
            emit({**item, **change})
            with self.assertRaises(ValueError):
                sqlite_load(self.root, "sqlite-load")
        for count, outcome in ((0, "pass"), (2, "pass"), (1, "skip"), (1, "fail")):
            emit(item, count, outcome)
            with self.assertRaises(ValueError):
                sqlite_load(self.root, "sqlite-load")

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
