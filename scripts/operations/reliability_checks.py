"""Validate the selected Go tests and restore evidence before claiming a pass."""

import json
from pathlib import Path
import re
import subprocess
import sys


def selected_tests(args):
    """Use Go's own build constraints and regexp engine, including -race."""
    args = list(args)
    pattern = "^Test"
    if "-run" in args:
        index = args.index("-run")
        pattern = args[index + 1]
        del args[index:index + 2]
    output = subprocess.check_output(
        ["go", "test", "-mod=readonly", "-json", "-list", pattern, *args], text=True
    )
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


def check_results(log, *, require_all=False):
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


def execute(log, args):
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
    return check_results(log, require_all="-run" in args)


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
