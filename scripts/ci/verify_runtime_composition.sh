#!/usr/bin/env bash

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
profile="${1:-pr}"
export GOWORK=off
cd "${repo_root}"

case "${profile}" in
  pr|heavy) ;;
  *)
    printf 'unknown Runtime composition profile %q; use pr or heavy\n' "${profile}" >&2
    exit 2
    ;;
esac

# Use the same Go discovery and top-level result checks as the Operations gate.
# Every required package must execute tests, including under -race.
evidence_dir="${RUNTIME_COMPOSITION_EVIDENCE_DIR:-${repo_root}/.artifacts/runtime-composition}/${profile}"
# The report path belongs to this script. Runtime rejects unknown RUNTIME_*
# settings, including CI-only variables inherited by configuration tests.
unset RUNTIME_COMPOSITION_EVIDENCE_DIR
mkdir -p "${evidence_dir}"
evidence_dir="$(cd "${evidence_dir}" && pwd)"
rm -f "${evidence_dir}/authoring.json" "${evidence_dir}/project-capabilities.json" \
  "${evidence_dir}/project-entrypoints.json" \
  "${evidence_dir}/sqlite-writers.log" "${evidence_dir}/race-sqlite-writers.log" \
  "${evidence_dir}/module-set.json" "${evidence_dir}/composition.log" "${evidence_dir}/trade-examples.log"
printf '==> verify pinned module graph\n'
go mod verify
go mod tidy -diff
go list -mod=readonly -m -f '{{.Path}} {{.Version}} {{.Sum}}' github.com/domainry/... > "${evidence_dir}/modules.txt"

suite() {
  local name="$1"
  shift
  local log="${evidence_dir}/${name}.log"
  printf '==> %s\n' "${name}"
  python3 -B scripts/operations/reliability_checks.py execute "${log}" "$@"
}

composition_suite() {
  local name="$1"
  shift
  suite "${name}" "$@" -count=1 -timeout=10m \
    ./runtime/bootstrap/runtime ./runtime/application/agenthost ./runtime/transport/http \
    -run '^(TestCompositionDependencyPin|TestFullModuleComposition|TestFullModulePermissionCompensation|TestPermissionSnapshotBusyRetry|TestIntegrationCallbackReplay|TestIntegrationCallbackIdentityAndScope|TestTenantEventReplay|TestConversationSourcePolicy|TestConversationSourcePolicyRejectsInvalidBatches)$'
}

sqlite_writer_suite() {
  local name="$1"
  shift
  suite "${name}" "$@" -p=1 -count=1 -timeout=10m \
    ./runtime/infrastructure/persistence/lifecyclemodule \
    ./runtime/infrastructure/persistence/database/publicationhandoff \
    ./runtime/application/publicationhandoff ./runtime/bootstrap/integrationtest/publication \
    -run '^(TestLifecycleSQLiteReservesWriterBeforeReadingPolicy|TestSQLiteWorkerQueuesOnlyLeaseWrites|TestWorkerStoreOwnsClaimFencingAndCompletion|TestOutboxRecoveryRotatesTenantsAcrossFullBatches|TestRecoveryRefillsOnlyAfterProgressAndDoesNotSpin|TestSQLitePublicationRecovery)$'
}

trade_examples_suite() {
  # Keep an exact selector so preflight catches a missing case and execute
  # rejects skips, including when other tests in the same package pass.
  local IFS='|'
  local tests=(
    TestPublicProjectCheck TestTradeProject TestLocalEnvironment TestOfflineReviewCommands
    TestProjectPurchaseReplay TestProjectAmendDraft TestProjectRuleReceiptAfterRepublication
    TestDeskRejectsUnregisteredWrites TestDeskQueryOnlyAcceptsPageControlsAndOwnedFilters
    TestRuleLookupOnlyAcceptsOnePublishedVersion TestDeskWriteNeedsOneKeyAndOneTypedBody
    TestQuoteResponseExcludesUploadReceipt TestCreatorNameRequiresVisibleMatchingParticipant
    TestRuleChangeAndDecision TestOpenAmountsAndLimits TestAmendFinalSnapshot TestRejectIncompleteOrFinalOrder
    TestQuoteBelongsToSupplierAndCannotBeReplaced TestContractInstant TestContractScopeAndBoundary
    TestIntegerRejectsLossyOrMissingFields TestOwnQuoteRequiresBoundScanEvidence
    TestLoadRejectsIncompleteOrForeignRows TestRulePublicationMapsOnlyVersionCollisions TestContractReadBoundary
    TestTradeReviewIdentityAndKey TestEverySidecarMovesWithPrivateData TestOrphanedSidecarCannotInitializeAnotherDatabase
    TestUploadTreeCannotImpersonateDatabaseOrKey TestUnsafeDataNeverMoves
  )
  suite trade-examples -count=1 -timeout=10m \
    ./examples/procurement ./examples/inventory/trade ./examples/procurement/cmd/review ./examples/procurement/reviewdata \
    ./examples/procurement/internal/domain/purchase ./examples/procurement/internal/httpapi/purchase \
    ./examples/procurement/internal/runtimebindings/purchase -run "^(${tests[*]})$"
}

host_packages=(
  ./runtime/bootstrap/runtime
  ./runtime/bootstrap/integrationtest
  ./runtime/bootstrap/transport
  ./runtime/infrastructure/persistence/database/tenantprovision
  ./runtime/application/businessevent
  ./runtime/transport/http/businessevents
  ./runtime/application/report/export/application
)
policy_packages=(
  ./runtime/platform/config
  ./runtime/platform/localization
  ./runtime/transport/http/discovery
  ./runtime/infrastructure/persistence/database/schema
  ./runtime/application/action
  ./runtime/domain/action/policy
  ./runtime/domain/action/validation
  ./runtime/domain/action/model
  ./runtime/domain/definition/model
  ./runtime/domain/invocation/contract
  ./runtime/domain/appschema/service
  ./runtime/application/workflow
  ./runtime/domain/workflow/contract
  ./runtime/domain/workflow/policy
  ./runtime/transport/http/workflows
  ./runtime/application/agenthost
  ./pkg/runtimeext
  ./pkg/runtimeext/recordop
  ./runtime/domain/automation/service
  ./runtime/domain/automation/validation
  ./runtime/domain/project/model
  ./runtime/domain/project/validation
  ./runtime/domain/publication/model
  ./runtime/domain/record
  ./runtime/domain/record/model
  ./runtime/domain/record/policy
  ./runtime/domain/record/runtime
  ./runtime/domain/record/validation
  ./runtime/domain/record/service
  ./runtime/domain/transaction/model
  ./runtime/application/automation
  ./runtime/application/notificationfacade
  ./runtime/application/devdata
  ./runtime/application/record
  ./runtime/application/recordmutation
  ./runtime/application/recordtimer
  ./runtime/domain/recordtimer/policy
  ./runtime/domain/recordtimer/projection
  ./runtime/application/upload
  ./runtime/transport/http/uploads
  ./runtime/transport/http/records
  ./runtime/bootstrap/composition
  ./runtime/infrastructure/persistence/database/appschema
)
transaction_packages=(
  ./runtime/infrastructure/persistence/database/record
  ./runtime/infrastructure/persistence/database/action
  ./runtime/infrastructure/persistence/database/notificationpublication
  ./runtime/infrastructure/persistence/database/transaction
  ./runtime/infrastructure/persistence/database/workflow
)
# Real-dialect tests can operate on a shared schema. The local profile must
# never opt into them by inheriting a heavy job's environment.
(
  unset RUNTIME_POSTGRES_TEST_DSN RUNTIME_MYSQL_TEST_DSN RUNTIME_REQUIRE_REAL_DIALECTS
  RUNTIME_OBSERVED_MODULE_SET="${evidence_dir}/module-set.json" composition_suite composition
  cmp config/runtime-module-set.lock.json "${evidence_dir}/module-set.json"
  sqlite_writer_suite sqlite-writers
  if [[ "${profile}" == "heavy" ]]; then
    composition_suite race-composition -race -p=1
    sqlite_writer_suite race-sqlite-writers -race
  fi
  RUNTIME_PROJECT_AUDIT_FILE="${evidence_dir}/authoring.json" suite host -count=1 -timeout=10m "${host_packages[@]}"
  suite external-project -count=1 -timeout=10m ./pkg/runtimehost -run '^Test(ProjectMainCompilesUsing|CheckProject|CheckModel|DevelopmentHTTP)'
  trade_examples_suite
  (
    cd examples/procurement/scripts
    bash -n review.sh
    python3 -B -m unittest test_bundle test_trade_evidence
  )
  suite project-policies -count=1 -timeout=10m "${policy_packages[@]}"
  suite transaction -count=1 -timeout=10m "${transaction_packages[@]}"
)

(
  cd scripts/operations
  python3 -B -m unittest test_reliability_checks
)
python3 -B -m unittest scripts.ci.test_project_capability_evidence
python3 -B scripts/ci/project_capability_evidence.py "${evidence_dir}"

if [[ "${profile}" == "pr" ]]; then
  exit 0
fi

: "${RUNTIME_POSTGRES_TEST_DSN:?RUNTIME_POSTGRES_TEST_DSN is required by the heavy composition gate}"
: "${RUNTIME_MYSQL_TEST_DSN:?RUNTIME_MYSQL_TEST_DSN is required by the heavy composition gate}"
export RUNTIME_REQUIRE_REAL_DIALECTS=1

suite race-host -race -p=1 -count=1 -timeout=20m "${host_packages[@]}"
suite race-transactions -race -p=1 -count=1 -timeout=20m "${transaction_packages[@]}" \
  -run '^(TestBusinessActionExecutionStoreHundredConcurrentClaimsHaveOneOwner|TestRecordMutationExecutionHundredConcurrentClaimsHaveOneOwner|TestRecordMutationHundredConcurrentUpdatesHaveNoLostUpdateOrPartialCommit|TestResourceLinkRollbackAfterPublicationInsert|TestRelayFencesConcurrentDuplicateWorkers|TestSQLUnitOfWorkRollsBackCancellationBeforeCommit|TestWorkflowExecutionReceiptStoreHundredConcurrentClaimsHaveOneOwner)$'
suite tenant-owners -p=1 -count=1 -timeout=20m ./runtime/infrastructure/persistence/database \
  -run '^(TestTenantOwnerPhysicalIsolationAcrossDialects|TestLifecyclePersistenceAcrossRealDialects)$'
suite persistence -p=1 -count=1 -timeout=30m "${transaction_packages[@]}" \
  ./runtime/infrastructure/persistence/database/operations \
  ./runtime/infrastructure/persistence/database/dialecttest \
  ./runtime/infrastructure/persistence/database/failure
