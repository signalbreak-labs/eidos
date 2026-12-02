package ir

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"
)

func number(text string) *json.Number {
	if text == "" {
		return nil
	}
	n := json.Number(text)
	return &n
}

func TestIntegerRange(t *testing.T) {
	for _, tt := range []struct{ minimum, exclusiveMinimum, maximum, exclusiveMaximum, want string }{
		{"", "", "", "", ".."},
		{"0.5", "", "10.5", "", "1..10"},
		{"-10.5", "", "-0.5", "", "-10..-1"},
		{"1", "", "3.0", "", "1..3"},
		{"", "5", "", "8", "6..7"},
		{"", "4.5", "", "8.5", "5..8"},
		{"", "-4.5", "", "-1.5", "-4..-2"},
		{"3", "5", "9", "8", "6..7"},
		{"1e3", "", "2.5e3", "", "1000..2500"},
		{"9007199254740993", "", "9007199254740995", "", "9007199254740993..9007199254740995"},
		{"-9223372036854775808", "", "9223372036854775807", "", ".."},
		{"-9223372036854775807", "", "9223372036854775806", "", "-9223372036854775807..9223372036854775806"},
		{"", "-9223372036854775808", "", "9223372036854775807", "-9223372036854775807..9223372036854775806"},
		{"", "", "18446744073709551615", "", ".. clipped"},
		{"-1e400", "", "1e999999999999999999999", "", ".. clipped"},
		{"1e-999999999", "", "", "1e-400", "1..0 empty"},
		{"-1e-400", "", "1e-400", "", "0..0"},
		{"0e999999999", "", "", "", "0.."},
		{"9223372036854775808", "", "", "", ".. empty"},
		{"", "9223372036854775807", "", "", ".. empty"},
		{"", "", "-1e30", "", ".. empty"},
		{"10", "", "3", "", "10..3 empty"},
		{"0.1", "", "0.9", "", "1..0 empty"},
	} {
		s := SchemaIR{
			Minimum: number(tt.minimum), ExclusiveMinimum: number(tt.exclusiveMinimum),
			Maximum: number(tt.maximum), ExclusiveMaximum: number(tt.exclusiveMaximum),
		}
		r := s.IntegerRange()
		got := ""
		if r.Min != nil {
			got += fmt.Sprint(*r.Min)
		}
		got += ".."
		if r.Max != nil {
			got += fmt.Sprint(*r.Max)
		}
		if r.Empty {
			got += " empty"
		}
		if r.Clipped {
			got += " clipped"
		}
		if got != tt.want {
			t.Errorf("%+v: got %q", tt, got)
		}
	}
}

func TestIntegerMultipleOf(t *testing.T) {
	for multipleOf, want := range map[string]int64{
		"": 1, "1": 1, "0.5": 1, "0.01": 1, "2.5": 5, "4": 4, "1e2": 100, "0.75": 3, "9007199254740993": 9007199254740993,
		"0": 0, "-2": 0, "1e30": 0, "1e999999999": 0, "x": 0,
	} {
		if got := (SchemaIR{MultipleOf: number(multipleOf)}).IntegerMultipleOf(); got != want {
			t.Errorf("multipleOf %s: got %d, want %d", multipleOf, got, want)
		}
	}
}

func TestFiniteFloat(t *testing.T) {
	for text, want := range map[string]string{"0.1": "0.1 true", "1e400": "+Inf false", "-1e-400": "-0 true", "x": "0 false", "": "0 false"} {
		v, ok := FiniteFloat(number(text))
		if got := fmt.Sprint(v, ok); got != want {
			t.Errorf("FiniteFloat(%s) = %s, want %s", text, got, want)
		}
	}
}
func TestNumberValues(t *testing.T) {
	cases := []struct {
		value   any
		integer any // nil if value is not an int64
		float   any // nil if value is not a float64
	}{
		{int64(math.MaxInt64), int64(math.MaxInt64), float64(1 << 63)},
		{int64(9007199254740993), int64(9007199254740993), float64(9007199254740992)},
		{uint64(5), int64(5), 5.0},
		{uint64(math.MaxInt64 + 1), nil, float64(1 << 63)},
		{7, int64(7), 7.0},
		{float32(0.5), nil, 0.5},
		{-float64(1 << 63), int64(math.MinInt64), -float64(1 << 63)},
		{float64(1 << 63), nil, float64(1 << 63)},
		{1e300, nil, 1e300},
		{math.NaN(), nil, math.NaN()},
		{json.Number("9007199254740993"), int64(9007199254740993), float64(9007199254740992)},
		{json.Number("18446744073709551616"), nil, float64(1 << 64)},
		{json.Number("1e400"), nil, nil},
		{"5", nil, nil},
		{true, nil, nil},
		{nil, nil, nil},
	}
	for _, tc := range cases {
		i, ok := IntegralValue(tc.value)
		if ok != (tc.integer != nil) || ok && i != tc.integer {
			t.Errorf("IntegralValue(%T(%v)) = %d, %t, want %v", tc.value, tc.value, i, ok, tc.integer)
		}
		f, ok := FloatValue(tc.value)
		if ok != (tc.float != nil) || ok && f != tc.float && !math.IsNaN(f) {
			t.Errorf("FloatValue(%T(%v)) = %v, %t, want %v", tc.value, tc.value, f, ok, tc.float)
		}
	}
}
