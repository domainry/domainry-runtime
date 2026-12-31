"""Bind each public project check to the actual test executions of this CI run."""
import json
import os
import sys
from pathlib import Path

HOST = "github.com/domainry/domainry-runtime/runtime/bootstrap/integrationtest"
SCHEMA = "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/appschema"
EXTRA = {
    "R01": [(HOST, "TestProjectBusinessNumberIsTransactionalAndReplaySafe"),
            (HOST, "TestProjectBusinessNumberConcurrentAllocationsDoNotRepeat"),
            (HOST, "TestProjectBusinessNumberFailureRollsBackSequenceHead")],
    "R03": [(SCHEMA, "TestProjectFieldPoliciesOnInstalledSQLiteModel"),
            (SCHEMA, "TestProjectOrdinaryCompositeIndexIsTenantScopedAndReconciled")],
    "R17": [(HOST, "TestProjectRecordPoliciesThroughActionAndSQLite/reject_amount_change"),
            (HOST, "TestProjectRecordPoliciesThroughActionAndSQLite/concurrent")],
    "R21": [(HOST, "TestProjectRelationGuardExactLimitAndLifecycle")],
    "R22": [(HOST, "TestProjectRelationGuardConcurrentInsertAndDisable")],
    "R27": [(HOST, "TestProjectLedgerRollbackAndFailClosed"),
            (HOST, "TestProjectLedgerConcurrentSourceAndReversalOfReversal"),
            (HOST, "TestProjectLedgerConcurrentReversals")],
    "conditional_update": [(HOST, "TestProjectConditionalUpdateConcurrentSpend")],
}


def passing_tests(log):
    passed = set()
    with log.open() as stream:
        for line in stream:
            event = json.loads(line)
            if event["Action"] in ("fail", "build-fail"):
                raise ValueError(f"failed suite in {log}")
            if event["Action"] == "pass" and event.get("Test"):
                passed.add((event["Package"], event["Test"]))
    return passed


def bind(report, passed):
    expected = [f"R{i:02}" for i in range(1, 32)] + ["conditional_update"]
    if report["schema"] != "domainry-project-audit-v1" or [c["id"] for c in report["cases"]] != expected:
        raise ValueError("incomplete public capability matrix")
    for case in report["cases"]:
        key = case["id"]
        required = [(HOST, f"TestProjectCapabilityAudit/{key}"), (HOST, case["test"]), *EXTRA.get(key, [])]
        for package, test in required:
            if (package, test) not in passed:
                raise ValueError(f"{key} missing pass for {package} {test}")
        case["passed_tests"] = [f"{pkg}#{test}" for pkg, test in dict.fromkeys(required)]
    return report


def main(directory):
    report = json.loads((directory / "authoring.json").read_text())
    bind(report, passing_tests(directory / "host.log") | passing_tests(directory / "project-policies.log"))
    if os.getenv("GITHUB_SHA"):
        report["source_commit"] = os.environ["GITHUB_SHA"]
    if os.getenv("GITHUB_REF_TYPE") == "tag":
        report["module_version"] = os.environ["GITHUB_REF_NAME"]
    (directory / "project-capabilities.json").write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
    print(f"{report['runtimeext_contract']}: verified {len(report['cases'])} project input pairs")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
