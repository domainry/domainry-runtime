"""Validate the selected Go tests and restore evidence before claiming a pass."""

import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys


def runtime_revision(root):
    """Bind the run to the actual Runtime sources, including uncommitted Go files."""
    commit = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=root, text=True).strip()
    files = [root / "go.mod", root / "go.sum"]
    for directory in ("runtime", "pkg", "testsupport"):
        files.extend((root / directory).rglob("*.go"))
    files.extend(path for path in (root / "scripts/operations").rglob("*")
                 if path.is_file() and path.suffix in {".py", ".sh", ".json", ".md"})
    digest = hashlib.sha256()
    for path in sorted(files):
        digest.update(path.relative_to(root).as_posix().encode() + b"\0")
        digest.update(hashlib.sha256(path.read_bytes()).digest())
    return {"commit": commit, "runtime_inputs_sha256": digest.hexdigest()}


def selected_tests(args):
    """Use Go's own build constraints and regexp engine, including -race."""
    args = list(args)
    pattern = "^Test"
    if "-run" in args:
        index = args.index("-run")
        pattern = args[index + 1]
        del args[index:index + 2]
    try:
        output = subprocess.check_output(
            ["go", "test", "-mod=readonly", "-json", "-list", pattern, *args], text=True
        )
    except subprocess.CalledProcessError as exc:
        # Go sends compiler diagnostics to JSON stdout even when listing tests.
        for line in (exc.stdout or "").splitlines():
            try:
                event = json.loads(line)
            except json.JSONDecodeError:
                print(line, file=sys.stderr)
                continue
            message = event.get("Output", "").strip()
            if message and not re.fullmatch(r"Test\w*", message):
                print(message, file=sys.stderr)
            if event.get("Action") in {"fail", "build-fail"}:
                print(line, file=sys.stderr)
        raise
    names = set()
    packages = set()
    for line in output.splitlines():
        event = json.loads(line)
        message = event.get("Output", "").strip()
        if event["Action"] == "start":
            packages.add(event["Package"])
        if re.fullmatch(r"Test\w*", message):
            names.add((event["Package"], message))
    # Group selectors of the form ^(TestA|TestB)$ must not hide a renamed
    # test just because another alternative still matches.
    exact = re.fullmatch(r"\^\((Test\w+(?:\|Test\w+)*)\)\$", pattern)
    if exact:
        missing = set(exact[1].split("|")) - {name for _, name in names}
        if missing:
            raise ValueError(f"required tests not found: {sorted(missing)}")
    if not names:
        raise ValueError(f"no tests selected for {args} with {pattern}")
    empty = packages - {package for package, _ in names}
    if empty:
        raise ValueError(f"packages without selected tests: {sorted(empty)}")
    return names


def check_results(log, *, require_all=False, expected=()):
    passed, skipped, packages = set(), set(), set()
    with log.open() as stream:
        for line in stream:
            event = json.loads(line)
            package = event.get("Package")
            name = event.get("Test", "")
            if event["Action"] == "start":
                packages.add(package)
            if not name or "/" in name:
                continue
            if event["Action"] == "pass":
                passed.add((package, name))
            elif event["Action"] == "skip":
                skipped.add((package, name))
    empty = packages - {package for package, _ in passed}
    if require_all and skipped:
        raise ValueError(f"{log.name}: required tests skipped: {sorted(skipped)}")
    # Go's -skip can omit a selected test entirely, with no skip event.
    # An identically named test in another package cannot stand in for it.
    missing = set(expected) - passed - skipped
    if missing:
        names = ", ".join(f"{package}#{name}" for package, name in sorted(missing))
        raise ValueError(f"{log.name}: missing top-level test results: {names}")
    if not passed or empty:
        raise ValueError(f"{log.name}: no passing tests in {sorted(empty)}")
    return {"passed": len(passed), "skipped": len(skipped)}


def recovery_drills(evidence, profile):
    if profile not in {"drill", "all"}:
        return []
    results = []
    for engine in ("sqlite", "postgres", "mysql"):
        path = evidence / "disaster-recovery" / f"runtime-dr-{engine}.json"
        item = json.loads(path.read_text())
        checks = item.get("checks")
        required = {"checksum", "schema", "critical_tables", "tenant_counts",
                    "outbox", "leases", "idempotency_receipts", "no_duplicate_terminal_effect"}
        if (item.get("engine") != engine or not item.get("backup_id")
                or not isinstance(checks, dict) or not required.issubset(checks)
                or any(value is not True for value in checks.values())):
            raise ValueError(f"{path}: incomplete or failed recovery checks")
        result = {"engine": engine, "evidence": str(path.relative_to(evidence))}
        for key in ("actual_rpo_seconds", "actual_rto_seconds"):
            value = item.get(key)
            if type(value) is not int or value < 0 or (key == "actual_rto_seconds" and not value):
                raise ValueError(f"{path}: invalid {key}")
            result[key] = value
        results.append(result)
    return results


def sqlite_load(evidence, profile):
    """Only a real lease and the receipt from this run's passing Go test count."""
    if profile not in {"sqlite-load", "load", "all"}:
        return None
    log = evidence / "sqlite-publication.log"
    test = "TestSQLitePublicationRecovery"
    package = "github.com/domainry/domainry-runtime/runtime/bootstrap/integrationtest/publication"
    with log.open() as stream:
        events = [event for event in map(json.loads, stream)
                  if event.get("Test") == test and event.get("Package") == package]
    if [e["Action"] for e in events if e["Action"] != "output"] != ["run", "pass"]:
        raise ValueError(f"{log}: expected one passing {test}")
    # test2json can split one long receipt across several Output events.
    output = "".join(event.get("Output", "") for event in events)
    marker = "sqlite-publication-recovery "
    receipts = [line.partition(marker)[2] for line in output.splitlines() if marker in line]
    if len(receipts) != 1:
        raise ValueError(f"{log}: expected one recovery receipt")
    item = json.loads(receipts[0])
    if not isinstance(item, dict) or not isinstance(item.get("audit"), dict) or not isinstance(item.get("enqueue"), dict):
        raise ValueError(f"{log}: incomplete recovery receipt")

    def integer(obj, key, expected=None):
        value = obj.get(key)
        if type(value) is not int or (value != expected if expected is not None else value <= 0):
            raise ValueError(f"{log}: invalid {key}")
        return value

    if (item.get("real_lease") is not True
            or item.get("interruption") != "process_kill_before_completion"
            or item.get("receiver") != "local_idempotent_journal"
            or not re.fullmatch(r"modernc\.org/sqlite@v[0-9]+\.[0-9]+\.[0-9]+", str(item.get("database")))):
        raise ValueError(f"{log}: unverified process, lease, receiver or SQLite driver")
    tenants = integer(item, "tenants")
    hot = integer(item, "hot_rows")
    small = integer(item, "rows_per_small_tenant")
    messages = integer(item, "messages", hot + (tenants - 1) * small)
    slots = integer(item, "recovery_slots")
    crash = integer(item, "effects_at_kill")
    integer(item, "producers", tenants)
    integer(item, "first_round_tenants", tenants)
    if not (tenants > slots and hot > (tenants - 1) * small and tenants <= crash < messages - slots):
        raise ValueError(f"{log}: insufficient backlog or tenant contention")
    load = item["enqueue"]
    integer(load, "requests", messages + tenants)
    integer(load, "errors", 0)
    if type(load.get("error_rate")) not in (float, int) or load["error_rate"] != 0:
        raise ValueError(f"{log}: enqueue errors")
    if not (integer(load, "p50_ns") <= integer(load, "p95_ns") <= integer(load, "p99_ns")
            <= integer(load, "duration_ns")):
        raise ValueError(f"{log}: invalid enqueue percentiles")
    if not (integer(item, "backlog_drained_ns") < integer(item, "lease_remaining_ns")
            <= integer(item, "recovery_ns") <= integer(item, "duration_ns") - load["duration_ns"]):
        raise ValueError(f"{log}: inconsistent recovery timings")
    audit = item["audit"]
    for key in ("accepted", "effects", "foreign_reads_attempted"):
        integer(audit, key, messages)
    integer(audit, "replayed_deliveries", 1)
    for key in ("foreign_reads_returned", "missing_messages", "duplicate_writes"):
        integer(audit, key, 0)
    return item


def execute(log, args):
    expected = selected_tests(args)
    with log.open("w") as stream:
        run = subprocess.run(["go", "test", "-mod=readonly", "-json", *args], stdout=stream)
    if run.returncode:
        # The last package to finish is often unrelated to an earlier failure.
        with log.open() as stream:
            failed = {event.get("Test") for event in map(json.loads, stream)
                      if event["Action"] in {"fail", "build-fail"}}
        with log.open() as stream:
            for event in map(json.loads, stream):
                if event.get("Test") in failed and "Output" in event:
                    print(event["Output"], end="", file=sys.stderr)
        raise ValueError(f"Go test failed, evidence: {log}")
    return check_results(log, require_all="-run" in args, expected=expected)


if __name__ == "__main__":
    try:
        if sys.argv[1] == "preflight":
            selected_tests(sys.argv[2:])
        elif sys.argv[1] == "execute":
            print(json.dumps(execute(Path(sys.argv[2]), sys.argv[3:])))
        else:
            raise ValueError("expected preflight or execute")
    except (ValueError, OSError, subprocess.CalledProcessError) as exc:
        sys.exit(str(exc))
