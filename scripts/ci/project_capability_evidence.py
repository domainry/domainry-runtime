"""Bind each public project check to the actual test executions of this CI run."""
import json
import os
import sys
from pathlib import Path

HOST = "github.com/domainry/domainry-runtime/runtime/bootstrap/integrationtest"
PUBLIC_HOST = "github.com/domainry/domainry-runtime/pkg/runtimehost"
RECORD_OP = "github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
RUNTIME = "github.com/domainry/domainry-runtime/runtime/bootstrap/runtime"
TRANSPORT = "github.com/domainry/domainry-runtime/runtime/bootstrap/transport"
ACTION = "github.com/domainry/domainry-runtime/runtime/application/action"
AGENT = "github.com/domainry/domainry-runtime/runtime/application/agenthost"
RECORD = "github.com/domainry/domainry-runtime/runtime/application/record"
UPLOAD = "github.com/domainry/domainry-runtime/runtime/application/upload"
RECORD_MODEL = "github.com/domainry/domainry-runtime/runtime/domain/record/model"
RECORD_HTTP = "github.com/domainry/domainry-runtime/runtime/transport/http/records"
UPLOAD_HTTP = "github.com/domainry/domainry-runtime/runtime/transport/http/uploads"
RECORD_RUNTIME = "github.com/domainry/domainry-runtime/runtime/domain/record/runtime"
RECORD_STORE = "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
WORKFLOW_STORE = "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/workflow"
PROJECT = "github.com/domainry/domainry-runtime/runtime/domain/project/validation"
SCHEMA = "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/appschema"
TENANT = "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/tenantprovision"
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


# Keep execution paths separate from the versioned authoring contract read by
# Plane. A parent test can pass even when an individual entry point is skipped.
EXPENSE_TEST = "TestExpensePolicyEntryPoints"
ENTRIES = ("http", "action", "agent", "scheduler", "workflow", "import")
CHECKS = ("replay", "unique", "precision", "required", "budget", "positive", "confirmed", "threshold")
ADAPTERS = ("http", "agent", "workflow", "scheduler")
ENTRY_TESTS = {
    TRANSPORT: [
        "TestPurchaseAgentAndSchedulerAdapters", EXPENSE_TEST,
        f"{EXPENSE_TEST}/competition", f"{EXPENSE_TEST}/restore",
        *(f"{EXPENSE_TEST}/{entry}/{check}" for entry in ENTRIES for check in CHECKS),
        *(f"TestRelationGuardEntryPoints/{entry}" for entry in ADAPTERS),
        "TestRelationGuardFailedReceipt", "TestAgentTaskActionRiskProposalAndPrimitiveBranches",
    ],
    HOST: [
        "TestPurchaseApprovalHTTP", "TestPurchaseApprovalEntryPoints",
        "TestProjectConstrainedImportAtomicity",
        *(f"TestProjectConstrainedImportAtomicity/{case}" for case in ("conditional", "composite", "temporal")),
        *(f"TestProjectRelationGuard{case}" for case in (
            "Action", "ActionStagedParentRequiresRead", "ExactLimitAndLifecycle", "VisibilityAndHiddenBlocker",
            "Import", "ProofAndFinalBatch", "ConcurrentInsertAndDisable", "IntegerLimit",
        )),
    ],
    ACTION: ["TestFailedInvocationDropsUncommittedResult"],
    AGENT: ["TestAgentToolActionCommitFailure"],
    RECORD: ["TestStructuredImportReportsConversionOnceAndKeepsIndependentIssues"],
    PROJECT: [f"TestScheduleChecksInvocationTargetNotEffectGrants/{case}"
              for case in ("declared_target", "effect_only", "record_action")],
}


def transaction_paths(test):
    return [(TRANSPORT, f"{test}/{entry}") for entry in ADAPTERS]


# Each group includes concurrent commits, receipt authorization and rollback.
# The host-owned signing key and worker loop live outside the fixture package.
TRANSACTION_TESTS = {
    "R27": [
        (RUNTIME, "TestProjectLedgerSigningKeyIsHostOwned"),
        (HOST, "TestProjectLedgerPostingThroughAction"),
        (HOST, "TestProjectLedgerOneActionPostsAcrossReplayPages"),
        (HOST, "TestProjectLedgerGuards"),
        (HOST, "TestProjectLedgerAsOfAndCorruption"),
        (HOST, "TestProjectLedgerPermissionScopeAppliesToNewAndCachedResults"),
        *EXTRA["R27"],
        *transaction_paths("TestLedgerEntryPoints"),
    ],
    "R28": [
        (HOST, "TestProjectOrderedClaimQueueAndReceipts"),
        (HOST, "TestProjectOrderedClaimIntersectsScopeBeforeSorting"),
        (HOST, "TestProjectOrderedClaimRollbackAndRevocation"),
        (HOST, "TestProjectOrderedClaimConcurrentLastTicket"),
        (HOST, "TestProjectOrderedClaimReceiptCannotCrossActors"),
        (HOST, "TestProjectOrderedClaimStateMachine"),
        (HOST, "TestProjectOrderedClaimRejectsIgnoredErrorsAndMissingCalls"),
        (HOST, "TestProjectOrderedClaimTenantIsolation"),
        (HOST, "TestProjectOrderedClaimConcurrentSameRequest"),
        (HOST, "TestProjectOrderedClaimUserAndVersion"),
        *transaction_paths("TestOrderedClaimEntryPoints"),
    ],
    "R30": [
        (RUNTIME, "TestProjectRecordTimerWorkerRecoversQuote"),
        (HOST, "TestProjectRecordTimerAccessAndRevocation"),
        (HOST, "TestProjectRecordTimerRejectsUnleasedAction"),
        (HOST, "TestProjectRecordTimerNoPartialSchedule"),
        (HOST, "TestProjectRecordTimerRollbackAndRetry"),
        (HOST, "TestProjectRecordTimerConcurrentCancelAndFire"),
        (HOST, "TestProjectRecordTimerConcurrentReplacements"),
        (HOST, "TestProjectRecordTimerStaleLeaseAfterRestart"),
        (HOST, "TestProjectRecordTimerHonorsBusinessStateAtDeadline"),
        (HOST, "TestProjectRecordTimerRescheduleAndRestart"),
        (HOST, "TestProjectRecordTimerCancelAndRecreate"),
        *transaction_paths("TestRecordTimerEntryPoints"),
    ],
}


def bind_entrypoints(host, policies):
    tests = []
    for package, required in ENTRY_TESTS.items():
        passed = host if package in (HOST, TRANSPORT) else policies
        for name in required:
            if (package, name) not in passed:
                raise ValueError(f"entrypoint missing pass for {package} {name}")
            tests.append(f"{package}#{name}")
    transactions = {}
    for key, required in TRANSACTION_TESTS.items():
        for package, name in required:
            if (package, name) not in host:
                raise ValueError(f"{key} missing transaction pass for {package} {name}")
        transactions[key] = [f"{package}#{name}" for package, name in required]
    return {"schema": "domainry-project-entrypoints-v1", "passed_tests": tests, "transaction_tests": transactions}


AGGREGATE_TESTS = {
    "host": [
        *transaction_paths("TestAggregateEntryPoints"),
        (TRANSPORT, "TestAggregateConcurrentHTTPAndAgent"),
        (TRANSPORT, "TestAggregateHiddenOrdersBlockBudgetCut"),
        *((HOST, f"TestProjectAggregate{case}") for case in (
            "ConcurrentRefunds", "MovesParentLimitsAndRestore", "ExactAmountsAndReplay",
            "ParentLimitFailureReplay", "ImportRollsBackAndReplaysBatch",
        )),
        *((HOST, f"TestProjectAggregateActionChecksFinalSetBeforeReceipt/{case}") for case in (
            "add_first", "release_first", "over_after_release", "over_release_first",
        )),
    ],
    "project-policies": [
        (ACTION, "TestAggregateInvocationConflictExposesOnlyRule"),
        (RECORD_RUNTIME, "TestRecordMutationAggregateFailureStoresOnlyCompiledPolicy"),
        (SCHEMA, "TestProjectAggregateRequiresWriteReservationBeforeMaterializingEitherTable"),
    ],
    "transaction": [
        *((RECORD_STORE, f"TestProjectAggregateBatchFinalStateAndSideEffects/{case}")
          for case in ("add-first", "release-first")),
        (RECORD_STORE, "TestProjectAggregateBatchChecksOldParentAndFinalValue"),
        (RECORD_STORE, "TestProjectAggregateBatchTenantIsolationAndExactIntegers"),
        (RECORD_STORE, "TestProjectAggregateRejectsDirectStorageWrites"),
        (WORKFLOW_STORE, "TestProjectAggregateWorkflowConflictRollsBackDecisionAndRecords"),
    ],
}


SUPPLIER_LIFECYCLE_TESTS = {
    "host": [
        *((TRANSPORT, f"TestSupplierDeleteEntryPoints/{entry}") for entry in ("delete", "http", "agent", "workflow")),
        *transaction_paths("TestSupplierRestoreEntryPoints"),
        (TRANSPORT, "TestSupplierRestoreEntryPoints/scope"),
        *((HOST, f"TestProjectRelationDelete{case}") for case in (
            "RestrictsHardAndSoftByDefault", "ClearsBothFieldsInOneUpdate", "ChecksFinalNoteContext",
            "OneAuditAndReplay", "ConcurrentCreate", "ChildLocks/lock", "ChildLocks/immutable",
            "RequiresChildAuthority/no_update", "RequiresChildAuthority/outside_scope",
            "Action/parent_only", "Action/wrong_child_operation", "Action/new_reference", "Action/rollback_then_retry",
        )),
        (HOST, "TestProjectExplicitChildDeletesBeforeParent"),
        (HOST, "TestProjectRestoreStatusRechecksReservationOnSQLite"),
        (HOST, "TestProjectRestoreRequiresBoundActionAndLiveUniqueKey"),
    ],
    "external-project": [
        *((PUBLIC_HOST, f"TestCheckModelRelationDelete/{case}") for case in (
            "optional_static", "restrict", "required", "not_a_relation", "unknown", "cascade", "empty",
            "module_target", "append_only", "not_updatable", "mixed",
        )),
        (PUBLIC_HOST, "TestCheckModelValidatesRestoreTargetAndMarkers"),
        (PUBLIC_HOST, "TestCheckProjectMatchesRestoreTransitionAndAuthority"),
    ],
    "project-policies": [
        (RECORD, "TestRestoreServiceOwnsCompleteRestoreTransaction"),
        (RECORD, "TestPlanRestoreMutationUsesObservedRevisionWithoutCommit"),
        (RECORD, "TestRestoreAuthorizationSchedulerAndOptionalDependencyEdges"),
    ],
    "transaction": [(RECORD_STORE, "TestProjectRelationBatchValidatesFinalLinks")],
}


LOCALIZED_TESTS = {
    "host": [
        *transaction_paths("TestLocalizedEntryPoints"),
        *((HOST, f"TestProjectLocalized{case}") for case in (
            "HTTP", "ReadWriteAndReplay", "ScopeAndMask", "FieldLock", "Import",
            "ActionDisplay", "ActionWriteAndRollback", "Audit",
        )),
    ],
    "external-project": [
        (PUBLIC_HOST, f"TestCheckModelLocalized/{case}") for case in (
            "text", "description", "false", "unique", "composite", "conditional",
            "numeric", "relation", "invalid_type", "mix", "missing",
        )
    ],
    "project-policies": [(RECORD_HTTP, "TestLocalizedContentHTTPQuery")],
    "transaction": [
        (RECORD_STORE, "TestRecordLocalizationCreateSearchSortFallbackAndDelete"),
        (RECORD_STORE, "TestRecordLocalizationContractRejectsUnstableFields"),
        (RECORD_STORE, "TestLocalizedValueCommitRejectsMalformedPlansBeforeWriting"),
        (RECORD_STORE, "TestErasedRecordCannotBeRecreatedByRawCommitOrLocalizedWriters"),
        (RECORD_STORE, "TestSubjectRecordErasureClearsTranslationsAtomicallyAndRetainsDeclaredEvidence"),
    ],
}


FILE_TESTS = {
    "host": [
        (HOST, "TestProjectFileClaimsRequireHostEvidence"),
        (HOST, "TestProjectFilePolicyWithLifecycleAndHTTP"),
        (HOST, "TestProjectFilePolicyWithLifecycleAndHTTP/record_lifecycle"),
        (HOST, "TestProjectFilePolicyWithLifecycleAndHTTP/agent_attachment"),
    ],
    "external-project": [
        (PUBLIC_HOST, "TestCheckModelFilePolicy"),
        *((PUBLIC_HOST, f"TestCheckModelFilePolicy/{case}") for case in (
            "wrong_type", "single", "unknown_field", "unique", "default", "mime",
            "unavailable", "duplicate", "empty_types", "size_zero", "size_over",
            "count_high", "count_zero", "empty", "disable_scan", "multi_policy",
        )),
    ],
    "project-policies": [
        (RECORD_MODEL, "TestBoundFileRejectsAmbiguousNamesAndDeletedRecords"),
        (ACTION, "TestUploadedFileExecutionRequiresExplicitFileAndObjectGrants"),
        (ACTION, "TestOpenVerifiedFileRequiresExactReadableRecordBinding"),
        (ACTION, "TestIssueFileDownloadRequiresGrantAndExactReadableRecordBinding"),
        *((ACTION, f"TestIssueFileDownloadRequiresGrantAndExactReadableRecordBinding/{case}")
          for case in ("deleted", "staged_delete", "staged_unlink", "wrong_record")),
        (UPLOAD, "TestFileCleanClaimRequiresAuthenticatedUploaderDespiteValidScanReceipt"),
        (UPLOAD, "TestFileCapabilityValidatesRecordReferenceAgainstUploadSubjectAndCleanEvidence"),
        (UPLOAD, "TestFileCapabilityOpenVerifiedRehashesStoredBytes"),
        (UPLOAD, "TestDerivedFileScanRetryRetainsOriginalPrincipal"),
        (UPLOAD, "TestFileCapabilityCreateDerivedSupportsConcurrentIdempotentReplay"),
        (UPLOAD, "TestFileDownloadTicketBindsCallerFileRecordAndExpiry"),
        (UPLOAD_HTTP, "TestServeUploadedFileAcceptsExactActionDownloadTicketWithoutNativeRecordGrant"),
        (UPLOAD_HTTP, "TestServeUploadedFileRejectsNonCleanRecordBoundDownloads"),
    ],
}


CHOICE_TESTS = {
    "host": [
        *transaction_paths("TestChoiceEntryPoints"),
        (TRANSPORT, "TestChoiceRecordLifecycle"),
        *((TRANSPORT, f"TestChoiceImportBatches/{case}") for case in (
            "malformed", "retire_after_preview", "revoke_between_chunks",
        )),
        (HOST, "TestProjectMultiSelectBoundsOnSQLiteAndImport"),
        (HOST, "TestProjectMultiSelectImportKeepsIndependentRequiredErrors"),
        *((HOST, f"TestProjectMultiSelectRejectsMalformedImportCells/{case}") for case in (
            "null", "boolean", "object", "number_item", "null_item", "trailing_json",
        )),
        *((HOST, f"TestProjectDictionary{case}") for case in (
            "HTTP", "HTTP/multi_select", "GrantsAndStableCodes", "RetirementAndAction",
            "ImportAndCommit", "MultiSelect", "RevocationAndInvalidMetadata",
        )),
    ],
    "external-project": [
        (PUBLIC_HOST, "TestCheckModelMultiSelectOptionsAndLimit"),
        *((PUBLIC_HOST, f"TestCheckModelDictionary/{case}") for case in (
            "valid", "new_key", "new_alias", "url", "expression", "missing", "default",
            "mixed", "not_select", "bad_target", "canonical_collision", "alias_collision",
            "empty_alias", "translation", "system",
        )),
    ],
    "project-policies": [
        (RECORD_MODEL, "TestRecordNormalizeMultiSelectCanonicalSet"),
        (RECORD_MODEL, "TestRecordNormalizeMultiSelectRejectsInvalidContracts"),
        (RECORD, "TestDictionaryDataExchangeRechecksStructuredRows"),
        (RECORD, "TestRecordImportProviderResetsAndReleasesAttemptState"),
        (RECORD, "TestRecordImportProviderIsolatesScopeAndSerializesDuplicates"),
    ],
}


INDEX_TESTS = {
    "project-policies": [
        *EXTRA["R03"],
        *((SCHEMA, f"TestProjectOrdinaryCompositeIndexRejectsInvalidDeclarations/{case}")
          for case in ("one_field", "unknown_field", "relation", "unique_duplicate")),
    ],
    "external-project": [
        (PUBLIC_HOST, "TestCheckModelClosedFieldPolicies"),
        *((PUBLIC_HOST, f"TestCheckModelClosedFieldPolicies/{case}")
          for case in ("redundant", "relation", "file", "json", "disabled")),
    ],
}


BOOKING_TESTS = {
    "host": [
        *transaction_paths("TestBookingEntryPoints"),
        (TRANSPORT, "TestBookingImportChecksEveryReference"),
        (HOST, "TestProjectTemporalExclusionAcrossScopesAndStatuses"),
        (HOST, "TestProjectTemporalExclusionConcurrentEmptySlot"),
        (HOST, "TestProjectRestoreStatusRechecksReservationOnSQLite"),
        (HOST, "TestProjectAtLeastOneOfChecksEveryReferenceAndRetainedAccess"),
        *((HOST, f"TestProjectAtLeastOneOfChecksEveryReferenceAndRetainedAccess/{case}")
          for case in ("empty", "wrong_id", "wrong_tenant", "second_invalid", "no_grant")),
        (HOST, "TestProjectRelationDeleteChecksFinalNoteContext"),
    ],
    "project-policies": [
        (SCHEMA, "TestProjectTemporalExclusionRequiresDatabaseSupportAndInstallsScopeIndex"),
    ],
    "transaction": [
        (RECORD_STORE, "TestTemporalWriteReservationAcquiresWriterBeforeReadingAndBoundsRetries"),
        (RECORD_STORE, "TestTemporalExclusionIsEnforcedInsideMutationTransaction"),
        (RECORD_STORE, "TestTemporalExclusionTransactionFailureWindows"),
    ],
    "external-project": [
        (PUBLIC_HOST, "TestCheckModelTemporalExclusion"),
        *((PUBLIC_HOST, f"TestCheckModelTemporalExclusion/{case}") for case in (
            "empty_scope", "unknown_scope", "duplicate_scope", "optional_scope", "same_boundary",
            "unknown_boundary", "optional_start", "unknown_status", "exclude_all", "duplicate",
        )),
        (PUBLIC_HOST, "TestCheckProjectValidatesThresholdPermissionAndRelationGroup"),
        *((PUBLIC_HOST, f"TestCheckProjectValidatesThresholdPermissionAndRelationGroup/{case}")
          for case in ("one_field", "duplicated_relation", "missing_relation", "not_relation", "required_relation")),
    ],
}


APPROVAL_TESTS = {
    "host": [
        *transaction_paths("TestApprovalTermsEntryPoints"),
        (HOST, "TestProjectRecordPoliciesThroughActionAndSQLite/approve"),
        *EXTRA["R17"],
    ],
    "project-policies": [(RECORD, "TestProjectFieldLockAfterAutomation")],
    "external-project": [
        (PUBLIC_HOST, "TestCheckProjectClosesPolicyReferencesAndRefreshesRelease"),
        *((PUBLIC_HOST, f"TestCheckProjectRejectsInvalidRecordPolicies/{case}") for case in (
            "no_lock_fields", "unknown_state", "duplicate_fields", "not_a_select", "unknown_initial",
            "duplicate_edge", "self_transition", "unknown_action", "wrong_handler_kind",
        )),
    ],
}


PROJECT_CONSUMER_TESTS = {
    "project-policies": [
        (RECORD_OP, name) for name in (
            "TestGetForUpdateDecodesOnlyAnExactTarget", "TestGuardAndDeniedWrites",
            "TestStagedRecordIdentity", "TestInteger",
        )
    ],
    "external-project": [
        (PUBLIC_HOST, "TestProjectMainCompilesUsingOnlyGeneratedCompositionAndRuntimehost"),
        (PUBLIC_HOST, "TestProjectMainCompilesUsingSaaSFactoryWithoutIdentityModule"),
        (PUBLIC_HOST, "TestDevelopmentHTTPExternalProject"),
        (PUBLIC_HOST, "TestDevelopmentHTTPRequiresCallbackAndLiveContext"),
        (PUBLIC_HOST, "TestDevelopmentHTTPClosesNonPublicAndExternalTargetsBeforeBootstrap"),
        *((PUBLIC_HOST, f"TestDevelopmentHTTPClosesNonPublicAndExternalTargetsBeforeBootstrap/{case}")
          for case in ("production", "postgres", "url", "dsn", "migration", "unified",
                       "management", "ops", "missing_public")),
    ],
}


def bind_suites(key, checks, suites):
    results = {}
    for suite, required in checks.items():
        for package, name in required:
            if (package, name) not in suites[suite]:
                raise ValueError(f"{key} missing {suite} pass for {package} {name}")
        results[suite] = [f"{package}#{name}" for package, name in required]
    return results


RETENTION_CHECKS = [
    (TENANT, "TestExternalInstallationPreservesProjectCapabilities"),
    (RUNTIME, "TestProjectRetentionSelection"),
    (RUNTIME, "TestProjectRecordRetentionAdmission"),
    (RUNTIME, "TestProjectRetentionStartup/open"),
    (HOST, "TestProjectRetentionGuardedMutations"),
    (HOST, "TestProjectRetentionProtectsErasureAfterPreparation"),
    (HOST, "TestProjectRetentionRollsBackActionAndReferences"),
    (HOST, "TestProjectRetentionModule"),
    (TRANSPORT, "TestRecordRetentionEntryPoints/scheduler"),
]
RETENTION_MISSING = [
    (RUNTIME, "TestProjectRetentionStartup/open/missing_port"),
    (TRANSPORT, "TestRecordRetentionEntryPoints/missing_port"),
]
RETENTION_ENABLED = [
    (RUNTIME, "TestProjectRetentionStartup/reopen"),
    *((TRANSPORT, f"TestRecordRetentionEntryPoints/{name}") for name in ("delete", "http", "agent", "workflow")),
]


def bind_record_retention(host, module_set, *, require_owner=False):
    """A missing owner can prove safe refusal only, never actual enforcement."""
    owners = [m for m in module_set["modules"] if m["key"] == "lifecycle"]
    if (len(owners) != 1 or owners[0]["implementation"] != "github.com/domainry/domainry-lifecycle"
            or not owners[0]["implementation_version"] or not owners[0]["implementation_sum"]):
        raise ValueError("R25 requires one observed Lifecycle module")
    missing = not host.isdisjoint(RETENTION_MISSING)
    if missing and (require_owner or not host.isdisjoint(RETENTION_ENABLED)):
        raise ValueError("R25 requires the transactional owner or has conflicting module outcomes")
    required = RETENTION_CHECKS + (RETENTION_MISSING if missing else RETENTION_ENABLED)
    for package, name in required:
        if (package, name) not in host:
            raise ValueError(f"R25 missing pass for {package} {name}")
    return {
        "mode": "missing_port" if missing else "transactional_owner",
        "lifecycle_version": owners[0]["implementation_version"],
        "lifecycle_sum": owners[0]["implementation_sum"],
        "passed_tests": [f"{pkg}#{test}" for pkg, test in required],
    }


def main(directory):
    report = json.loads((directory / "authoring.json").read_text())
    host = passing_tests(directory / "host.log")
    policies = passing_tests(directory / "project-policies.log")
    bind(report, host | policies)
    entries = bind_entrypoints(host, policies)
    suites = {
        "host": host, "project-policies": policies,
        "transaction": passing_tests(directory / "transaction.log"),
        "external-project": passing_tests(directory / "external-project.log"),
    }
    entries["aggregate_tests"] = bind_suites("R12", AGGREGATE_TESTS, suites)
    entries["supplier_lifecycle_tests"] = bind_suites("R04/R05", SUPPLIER_LIFECYCLE_TESTS, suites)
    entries["localized_tests"] = bind_suites("R06", LOCALIZED_TESTS, suites)
    entries["file_tests"] = bind_suites("R07", FILE_TESTS, suites)
    entries["choice_tests"] = bind_suites("R08/R09", CHOICE_TESTS, suites)
    entries["index_tests"] = bind_suites("R03", INDEX_TESTS, suites)
    entries["booking_tests"] = bind_suites("R11/R23", BOOKING_TESTS, suites)
    entries["approval_tests"] = bind_suites("R17/R19", APPROVAL_TESTS, suites)
    entries["consumer_tests"] = bind_suites("consumer", PROJECT_CONSUMER_TESTS, suites)
    entries["record_retention"] = bind_record_retention(
        host, json.loads((directory / "module-set.json").read_text()),
        require_owner=os.getenv("RUNTIME_REQUIRE_RECORD_RETENTION") == "1",
    )
    entries["runtimeext_contract"] = report["runtimeext_contract"]
    provenance = {}
    if os.getenv("GITHUB_SHA"):
        provenance["source_commit"] = os.environ["GITHUB_SHA"]
    if os.getenv("GITHUB_REF_TYPE") == "tag":
        provenance["module_version"] = os.environ["GITHUB_REF_NAME"]
    for name, data in (("project-entrypoints", entries), ("project-capabilities", report)):
        data.update(provenance)
        (directory / f"{name}.json").write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n")
    transaction_count = sum(map(len, entries["transaction_tests"].values()))
    print(f"verified {len(entries['passed_tests'])} entrypoint and {transaction_count} transaction test results")
    print(f"R12: verified {sum(map(len, entries['aggregate_tests'].values()))} aggregate test results")
    print(f"R04/R05: verified {sum(map(len, entries['supplier_lifecycle_tests'].values()))} supplier lifecycle test results")
    print(f"R06: verified {sum(map(len, entries['localized_tests'].values()))} localized content test results")
    print(f"R07: verified {sum(map(len, entries['file_tests'].values()))} file test results")
    print(f"R08/R09: verified {sum(map(len, entries['choice_tests'].values()))} choice test results")
    print(f"R03: verified {sum(map(len, entries['index_tests'].values()))} index test results")
    print(f"R11/R23: verified {sum(map(len, entries['booking_tests'].values()))} booking test results")
    print(f"R17/R19: verified {sum(map(len, entries['approval_tests'].values()))} approval test results")
    print(f"consumer: verified {sum(map(len, entries['consumer_tests'].values()))} package and HTTP test results")
    retention = entries["record_retention"]
    print(f"R25: Lifecycle {retention['lifecycle_version']} {retention['mode']} ({len(retention['passed_tests'])} tests)")
    print(f"{report['runtimeext_contract']}: verified {len(report['cases'])} project input pairs")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
