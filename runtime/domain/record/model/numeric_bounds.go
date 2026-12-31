package recordmodel

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/shopspring/decimal"
)

// NumericBounds default to inclusive. An omitted endpoint is unbounded, while "0"
// is a real endpoint. Both model defaults and writes use the same comparison.
type NumericBounds struct {
	Min, Max                   json.Number
	MinExclusive, MaxExclusive bool
}

var (
	ErrBelowMinimum = errors.New("value is below minimum")
	ErrAboveMaximum = errors.New("value is above maximum")
)

// parseBoundedNumber limits exponent expansion before rounding or rescaling.
func parseBoundedNumber(text string) (decimal.Decimal, error) {
	value, err := decimal.NewFromString(text)
	if err != nil || value.Exponent() < -1024 || value.Exponent() > 1024 {
		return decimal.Decimal{}, errors.New("invalid numeric value")
	}
	return value, nil
}

func (b NumericBounds) Validate() error {
	if b.MinExclusive && b.Min == "" || b.MaxExclusive && b.Max == "" {
		return errors.New("exclusive bound requires an endpoint")
	}
	var minimum decimal.Decimal
	for i, raw := range []json.Number{b.Min, b.Max} {
		if raw == "" {
			continue
		}
		number, err := parseBoundedNumber(raw.String())
		if err != nil {
			return fmt.Errorf("invalid numeric bound %q", raw)
		}
		if i == 0 {
			minimum = number
		} else if b.Min != "" {
			if minimum.GreaterThan(number) {
				return errors.New("min exceeds max")
			}
			if minimum.Equal(number) && (b.MinExclusive || b.MaxExclusive) {
				return errors.New("empty numeric interval")
			}
		}
	}
	return nil
}

// Check compares the canonical value after field-specific rounding.
func (b NumericBounds) Check(normalized string) error {
	value, err := parseBoundedNumber(normalized)
	if err != nil {
		return err
	}
	if b.Min != "" {
		min, err := parseBoundedNumber(b.Min.String())
		if err != nil || value.LessThan(min) || b.MinExclusive && value.Equal(min) {
			return ErrBelowMinimum
		}
	}
	if b.Max != "" {
		max, err := parseBoundedNumber(b.Max.String())
		if err != nil || value.GreaterThan(max) || b.MaxExclusive && value.Equal(max) {
			return ErrAboveMaximum
		}
	}
	return nil
}

// CompareNormalizedNumbers compares canonical values with independent scales.
// Reapplying the left operand's rounding to the right could erase a difference.
func CompareNormalizedNumbers(left, right string) (int, error) {
	a, err := parseBoundedNumber(left)
	if err != nil {
		return 0, err
	}
	b, err := parseBoundedNumber(right)
	if err != nil {
		return 0, err
	}
	return a.Cmp(b), nil
}

// ValidateStorage rejects intervals with no representable value. Integer and
// fixed-point domains are discrete even when their declarations use decimals.
func (b NumericBounds) ValidateStorage(kind string, config RecordDecimalConfig) error {
	if err := b.Validate(); err != nil {
		return err
	}
	var scale int32
	var low, high decimal.Decimal
	switch kind {
	case "integer":
		low, high = decimal.NewFromInt(math.MinInt64), decimal.NewFromInt(math.MaxInt64)
	case "currency", "percent":
		scale = config.Scale
		high = decimal.New(1, int32(config.Precision)).Sub(decimal.NewFromInt(1))
		low = high.Neg()
	default:
		return nil
	}
	if b.Min != "" {
		minimum, _ := parseBoundedNumber(b.Min.String())
		units := minimum.Shift(scale)
		first := units.Ceil()
		if b.MinExclusive && units.Equal(first) {
			first = first.Add(decimal.NewFromInt(1))
		}
		low = decimal.Max(low, first)
	}
	if b.Max != "" {
		maximum, _ := parseBoundedNumber(b.Max.String())
		units := maximum.Shift(scale)
		last := units.Floor()
		if b.MaxExclusive && units.Equal(last) {
			last = last.Sub(decimal.NewFromInt(1))
		}
		high = decimal.Min(high, last)
	}
	if low.GreaterThan(high) {
		return errors.New("numeric interval contains no representable value")
	}
	return nil
}
