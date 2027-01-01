package stock

import (
	"testing"

	domain "github.com/domainry/domainry-runtime/examples/inventory/internal/domain/stock"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

func TestBalanceScope(t *testing.T) {
	r := runtimeext.LedgerBalance{AccountID: "s", Currency: "CNY", Bucket: "held", Amount: "3.75"}
	if got, err := readBalances("s", []runtimeext.LedgerBalance{r}); err != nil || got.Held != "3.75" || got.Consumed != "0.00" {
		t.Fatal(got, err)
	}
	for _, tc := range [][]runtimeext.LedgerBalance{
		{r, r},
		{{AccountID: "other", Currency: "CNY", Bucket: "held", Amount: "3.75"}},
		{{AccountID: "s", Currency: "USD", Bucket: "held", Amount: "3.75"}},
		{{AccountID: "s", Currency: "CNY", Bucket: "extra", Amount: "3.75"}},
		{{AccountID: "s", Currency: "CNY", Bucket: "held", Amount: ""}},
	} {
		if _, err := readBalances("s", tc); err != domain.ErrInconsistent {
			t.Fatalf("accepted %+v", tc)
		}
	}
}
