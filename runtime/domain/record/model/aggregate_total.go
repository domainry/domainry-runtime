package recordmodel

import "github.com/shopspring/decimal"

// AggregateTotal accumulates exact values without rounding the intermediate
// result to the storage width of a single row. A valid total can exceed it.
type AggregateTotal struct {
	value decimal.Decimal
}

func (total *AggregateTotal) Add(canonical string) error {
	n, err := parseBoundedNumber(canonical)
	if err != nil {
		return err
	}
	total.value = total.value.Add(n)
	return nil
}

func (total AggregateTotal) Within(limit string) (bool, error) {
	n, err := parseBoundedNumber(limit)
	if err != nil {
		return false, err
	}
	return total.value.Cmp(n) <= 0, nil
}
