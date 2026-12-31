import json
import tempfile
import unittest
from pathlib import Path

from scripts.ci import project_capability_evidence as evidence


class EvidenceTest(unittest.TestCase):
    def setUp(self):
        self.report = {"schema": "domainry-project-audit-v1", "cases": []}
        self.passes = set()
        for key in [f"R{i:02}" for i in range(1, 32)] + ["conditional_update"]:
            test = "TestBehavior" + key
            self.report["cases"].append({"id": key, "test": test})
            self.passes.add((evidence.HOST, test))
            self.passes.add((evidence.HOST, "TestProjectCapabilityAudit/" + key))
            self.passes.update(evidence.EXTRA.get(key, []))

    def test_real_cases_require_their_exact_package_and_subtest(self):
        result = evidence.bind(self.report, self.passes)
        self.assertIn(
            evidence.SCHEMA + "#TestProjectFieldPoliciesOnInstalledSQLiteModel",
            result["cases"][2]["passed_tests"],
        )
        self.assertIn(
            evidence.SCHEMA + "#TestProjectOrdinaryCompositeIndexIsTenantScopedAndReconciled",
            result["cases"][2]["passed_tests"],
        )
        for package, name in [
            (evidence.SCHEMA, "TestProjectFieldPoliciesOnInstalledSQLiteModel"),
            (evidence.SCHEMA, "TestProjectOrdinaryCompositeIndexIsTenantScopedAndReconciled"),
            (evidence.HOST, "TestProjectCapabilityAudit/R17"),
            (evidence.HOST, "TestProjectLedgerRollbackAndFailClosed"),
            (evidence.HOST, "TestProjectConditionalUpdateConcurrentSpend"),
        ]:
            with self.subTest(name=name), self.assertRaisesRegex(ValueError, "missing pass"):
                evidence.bind(self.report, self.passes - {(package, name)} | {("wrong", name)})

    def test_partial_or_duplicate_cases_are_rejected(self):
        self.report["cases"][16] = self.report["cases"][0]
        with self.assertRaisesRegex(ValueError, "incomplete"):
            evidence.bind(self.report, self.passes)

    def test_skips_and_failures_do_not_supply_evidence(self):
        with tempfile.TemporaryDirectory() as tmp:
            log = Path(tmp) / "host.log"
            event = {"Test": "TestHost", "Package": evidence.HOST, "Action": "skip"}
            log.write_text(json.dumps(event))
            self.assertEqual(evidence.passing_tests(log), set())
            event["Action"] = "fail"
            log.write_text(json.dumps(event))
            with self.assertRaisesRegex(ValueError, "failed suite"):
                evidence.passing_tests(log)


if __name__ == "__main__":
    unittest.main()
