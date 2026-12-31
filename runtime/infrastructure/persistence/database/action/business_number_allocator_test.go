package action

import (
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
)

func TestBusinessNumberAllocatorIsTransactionalAndScoped(t *testing.T) {
	store := openStoreForGeneratedListTest(t)
	defer store.Close()
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	allocator := NewBusinessNumberAllocator(store)
	request := runtimeext.BusinessNumberAllocation{TenantID: "tenant-a", ApplicationKey: "crm", ObjectKey: "purchase", Prefix: "PO", Period: "20261230", Width: 4}

	rolledBack, err := store.RuntimeProfile().BeginWrite(t.Context(), store.DB())
	if err != nil {
		t.Fatal(err)
	}
	rolledBackContext := database.WithActionExecutionTransaction(t.Context(), rolledBack)
	first, err := allocator.Allocate(rolledBackContext, request)
	if err != nil || first.Sequence != 1 || first.Value != "PO-20261230-0001" {
		t.Fatalf("rolled back allocation=%#v err=%v", first, err)
	}
	if err := rolledBack.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}

	committed, err := store.RuntimeProfile().BeginWrite(t.Context(), store.DB())
	if err != nil {
		t.Fatal(err)
	}
	committedContext := database.WithActionExecutionTransaction(t.Context(), committed)
	first, err = allocator.Allocate(committedContext, request)
	if err != nil || first.Sequence != 1 {
		t.Fatalf("committed allocation=%#v err=%v", first, err)
	}
	if err := committed.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	next, err := store.RuntimeProfile().BeginWrite(t.Context(), store.DB())
	if err != nil {
		t.Fatal(err)
	}
	nextContext := database.WithActionExecutionTransaction(t.Context(), next)
	second, err := allocator.Allocate(nextContext, request)
	if err != nil || second.Sequence != 2 || second.Value != "PO-20261230-0002" {
		t.Fatalf("second allocation=%#v err=%v", second, err)
	}
	if err := next.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}

	other := request
	other.TenantID = "tenant-b"
	check, err := store.RuntimeProfile().BeginWrite(t.Context(), store.DB())
	if err != nil {
		t.Fatal(err)
	}
	checkContext := database.WithActionExecutionTransaction(t.Context(), check)
	otherResult, err := allocator.Allocate(checkContext, other)
	if err != nil || otherResult.Sequence != 1 {
		t.Fatalf("other tenant allocation=%#v err=%v", otherResult, err)
	}
	if err := check.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
}
