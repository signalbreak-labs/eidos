package ir

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// maxBoundExponent limits the exponents that rational expands. Far fewer
// digits are needed to tell a bound from the limits of int64 and from zero.
const maxBoundExponent = 64

// rational returns the exact value of n, or nil if n is not a number. Numbers
// that are much larger or much smaller than anything an int64 can be compared
// with are replaced by one of the same sign that compares the same way, because
// expanding an exponent such as 1e999999999 would use up all memory.
func rational(n json.Number) *big.Rat {
	text := n.String()
	mantissa, exponent, hasExponent := strings.Cut(strings.ToLower(text), "e")
	if hasExponent {
		value, ok := new(big.Rat).SetString(mantissa)
		exp, err := strconv.Atoi(exponent)
		if !ok || (err != nil && !errors.Is(err, strconv.ErrRange)) {
			return nil
		}
		if value.Sign() == 0 {
			return value
		}
		digits := len(mantissa) + maxBoundExponent
		if exp > digits || exp < -digits {
			scale := new(big.Rat).SetFrac(new(big.Int).Lsh(big.NewInt(1), 2*maxBoundExponent), big.NewInt(1))
			if exp < 0 {
				scale.Inv(scale)
			}
			return scale.Mul(scale, big.NewRat(int64(value.Sign()), 1))
		}
	}
	value, ok := new(big.Rat).SetString(text)
	if !ok {
		return nil
	}
	return value
}

// floor returns the largest integer that is not greater than r.
func floor(r *big.Rat) *big.Int {
	return new(big.Int).Div(r.Num(), r.Denom()) // Euclidean; Denom is positive
}

// IntegerRange is a set of consecutive int64 values. A nil limit means that
// the range reaches to the limit of int64 on that side.
type IntegerRange struct {
	Min, Max *int64
	// Empty reports that no int64 is in the range.
	Empty bool
	// Clipped reports that a bound allows integers that an int64 cannot hold.
	Clipped bool
}

// lowerBound returns the smallest integer that is at least n, or greater than n
// if n is exclusive. It returns nil if there is no bound.
func lowerBound(n *json.Number, exclusive bool) *big.Int {
	if n == nil {
		return nil
	}
	r := rational(*n)
	if r == nil {
		return nil
	}
	v := floor(r)
	if exclusive || !r.IsInt() {
		v.Add(v, big.NewInt(1))
	}
	return v
}

// upperBound is the counterpart of lowerBound.
func upperBound(n *json.Number, exclusive bool) *big.Int {
	if n == nil {
		return nil
	}
	r := rational(*n)
	if r == nil {
		return nil
	}
	v := floor(r)
	if exclusive && r.IsInt() {
		v.Sub(v, big.NewInt(1))
	}
	return v
}

// tightest returns the larger one of two lower bounds (direction 1) or the
// smaller one of two upper bounds (-1). A nil bound is absent.
func tightest(direction int, a, b *big.Int) *big.Int {
	if a == nil || (b != nil && b.Cmp(a) == direction) {
		return b
	}
	return a
}

// IntegerRange returns the integers that minimum, maximum, exclusiveMinimum
// and exclusiveMaximum allow. The bounds may be fractional: integers of at
// least 0.5 are those of at least 1.
func (s SchemaIR) IntegerRange() IntegerRange {
	lo := tightest(1, lowerBound(s.Minimum, false), lowerBound(s.ExclusiveMinimum, true))
	hi := tightest(-1, upperBound(s.Maximum, false), upperBound(s.ExclusiveMaximum, true))

	minInt, maxInt := big.NewInt(math.MinInt64), big.NewInt(math.MaxInt64)
	var out IntegerRange
	out.Empty = (lo != nil && lo.Cmp(maxInt) > 0) || (hi != nil && hi.Cmp(minInt) < 0) || (lo != nil && hi != nil && lo.Cmp(hi) > 0)
	out.Clipped = (lo != nil && lo.Cmp(minInt) < 0) || (hi != nil && hi.Cmp(maxInt) > 0)
	if lo != nil && lo.Cmp(minInt) > 0 && lo.IsInt64() {
		v := lo.Int64()
		out.Min = &v
	}
	if hi != nil && hi.Cmp(maxInt) < 0 && hi.IsInt64() {
		v := hi.Int64()
		out.Max = &v
	}
	return out
}

// IntegerMultipleOf returns the number whose multiples are exactly the integers
// that multipleOf allows: an integer is a multiple of 2.5 if and only if it is
// one of 5. It returns 1 if there is no multipleOf or it allows every integer,
// and 0 if multipleOf is not positive or only allows 0 among the int64 values.
func (s SchemaIR) IntegerMultipleOf() int64 {
	if s.MultipleOf == nil {
		return 1
	}
	r := rational(*s.MultipleOf)
	if r == nil || r.Sign() <= 0 || !r.Num().IsInt64() {
		return 0
	}
	// With r in lowest terms, n/r = n*denominator/numerator is an integer if
	// and only if the numerator divides n.
	return r.Num().Int64()
}

// CompareNumbers returns -1 if a is less than b, 1 if it is greater, and 0 if
// they are equal, not numbers, or too extreme for the difference to matter.
func CompareNumbers(a, b json.Number) int {
	x, y := rational(a), rational(b)
	if x == nil || y == nil {
		return 0
	}
	return x.Cmp(y)
}

// FiniteFloat returns the float64 nearest to n. It reports false if n is nil,
// not a number, or beyond the float64 range.
func FiniteFloat(n *json.Number) (float64, bool) {
	if n == nil {
		return 0, false
	}
	v, err := n.Float64()
	return v, err == nil && !math.IsInf(v, 0) && !math.IsNaN(v)
}

// FloatValue returns the nearest float64 to v, which is a number in a spec
// (int64, uint64, float64 or json.Number) or one set in Go code. It reports
// false for any other value and for numbers beyond the float64 range.
func FloatValue(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// IntegralValue returns the exact value of v if it is an integer in the int64
// range. Integers are never converted to float64 on the way, which would round
// values above 2^53.
func IntegralValue(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case uint64:
		if n > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i, true
		}
	}
	f, ok := FloatValue(v)
	// 2^63 is the smallest float64 above the int64 range. Converting a value
	// outside of the range has a result that depends on the architecture.
	if !ok || f != math.Trunc(f) || f < -1<<63 || f >= 1<<63 {
		return 0, false
	}
	return int64(f), true
}
