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

    def test_entrypoint_matrix_requires_each_leaf_in_the_correct_suite(self):
        host = {(package, name) for package in (evidence.HOST, evidence.TRANSPORT)
                for name in evidence.ENTRY_TESTS[package]}
        for tests in evidence.TRANSACTION_TESTS.values():
            host.update(tests)
        policies = {(package, name) for package in (evidence.RECORD, evidence.PROJECT, evidence.ACTION, evidence.AGENT)
                    for name in evidence.ENTRY_TESTS[package]}
        result = evidence.bind_entrypoints(host, policies)
        self.assertEqual(len(set(result["passed_tests"])), 78)
        self.assertEqual({key: len(set(names)) for key, names in result["transaction_tests"].items()},
                         {"R27": 13, "R28": 14, "R30": 15})
        for key, tests in evidence.TRANSACTION_TESTS.items():
            for missing in tests:
                with self.subTest(test=missing), self.assertRaisesRegex(ValueError, f"{key} missing transaction pass"):
                    evidence.bind_entrypoints(host - {missing}, policies | {missing})
        for missing in [
            (evidence.TRANSPORT, "TestExpensePolicyEntryPoints/workflow/threshold"),
            (evidence.TRANSPORT, "TestExpensePolicyEntryPoints/import/unique"),
            (evidence.TRANSPORT, "TestExpensePolicyEntryPoints/competition"),
            (evidence.TRANSPORT, "TestPurchaseAgentAndSchedulerAdapters"),
            (evidence.TRANSPORT, "TestRelationGuardEntryPoints/agent"),
            (evidence.TRANSPORT, "TestRelationGuardFailedReceipt"),
            (evidence.HOST, "TestProjectRelationGuardConcurrentInsertAndDisable"),
            (evidence.HOST, "TestProjectConstrainedImportAtomicity/temporal"),
        ]:
            with self.subTest(test=missing), self.assertRaisesRegex(ValueError, "entrypoint missing pass"):
                evidence.bind_entrypoints(host - {missing} | {("wrong", missing[1])}, policies | {missing})
        for missing in policies:
            with self.subTest(test=missing), self.assertRaisesRegex(ValueError, "entrypoint missing pass"):
                evidence.bind_entrypoints(host | {missing}, policies - {missing})

    def test_cross_suite_evidence_requires_correct_suite_package_and_subtest(self):
        for key, checks, counts in [
            ("R12", evidence.AGGREGATE_TESTS, {"host": 15, "project-policies": 3, "transaction": 6}),
            ("R04/R05", evidence.SUPPLIER_LIFECYCLE_TESTS, {"host": 25, "project-policies": 3, "external-project": 13, "transaction": 1}),
            ("R06", evidence.LOCALIZED_TESTS, {"host": 12, "project-policies": 1, "external-project": 11, "transaction": 5}),
            ("R07", evidence.FILE_TESTS, {"host": 4, "project-policies": 16, "external-project": 17}),
            ("R08/R09", evidence.CHOICE_TESTS, {"host": 23, "project-policies": 5, "external-project": 16}),
            ("R03", evidence.INDEX_TESTS, {"project-policies": 6, "external-project": 6}),
            ("R11/R23", evidence.BOOKING_TESTS, {"host": 15, "project-policies": 1, "transaction": 3, "external-project": 17}),
            ("R17/R19", evidence.APPROVAL_TESTS, {"host": 7, "project-policies": 1, "external-project": 10}),
            ("consumer", evidence.PROJECT_CONSUMER_TESTS, {"project-policies": 4, "external-project": 14}),
        ]:
            suites = {name: set(tests) for name, tests in checks.items()}
            result = evidence.bind_suites(key, checks, suites)
            self.assertEqual({name: len(set(tests)) for name, tests in result.items()}, counts)
            for name, tests in suites.items():
                for missing in tests:
                    moved = {suite: passed | {missing} for suite, passed in suites.items()}
                    moved[name] = tests - {missing} | {("wrong", missing[1])}
                    with self.subTest(test=missing), self.assertRaisesRegex(ValueError, f"{key} missing {name} pass"):
                        evidence.bind_suites(key, checks, moved)

    def test_retention_requires_agreement_between_startup_and_entrypoints(self):
        owner = {"key": "lifecycle", "implementation": "github.com/domainry/domainry-lifecycle",
                 "implementation_version": "v0.1.0", "implementation_sum": "h1:example"}
        observed = {"modules": [owner]}
        missing = set(evidence.RETENTION_CHECKS + evidence.RETENTION_MISSING)
        live = set(evidence.RETENTION_CHECKS + evidence.RETENTION_ENABLED)
        for tests, mode, count in ((missing, "missing_port", 11), (live, "transactional_owner", 14)):
            result = evidence.bind_record_retention(tests, observed)
            self.assertEqual(result["mode"], mode)
            self.assertEqual(len(set(result["passed_tests"])), count)
            for case in tests:
                with self.subTest(test=case), self.assertRaisesRegex(ValueError, "R25 missing pass"):
                    evidence.bind_record_retention(tests - {case} | {("wrong", case[1])}, observed)
        with self.assertRaisesRegex(ValueError, "conflicting"):
            evidence.bind_record_retention(missing | live, observed)
        with self.assertRaisesRegex(ValueError, "requires the transactional owner"):
            evidence.bind_record_retention(missing, observed, require_owner=True)
        for invalid in ([], [owner, owner], [{**owner, "implementation_sum": ""}]):
            with self.assertRaisesRegex(ValueError, "observed Lifecycle"):
                evidence.bind_record_retention(live, {"modules": invalid})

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
