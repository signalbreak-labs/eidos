package generator

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"

	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// This file derives placeholder values for generated configuration text (docs
// examples, .tftest.hcl modules, acceptance-test configs) from the same JSON
// Schema constraints the validator emitters read (internal/schema
// standard_validators.go and validators.go), so a generated config can never
// violate a validator generated from the same schema. Before this existed the
// placeholders were type-only ("example", 0, …), so a spec declaring an enum
// produced a provider whose own acceptance test failed at plan time: the
// config's ship_type = "example" was rejected by the generated
// stringvalidator.OneOf(["SHIP_PROBE", …]) — surfaced as a CI failure in the
// generated spacetraders provider. Every value here is derived
// deterministically (const, then the enum members, then the default or the
// values next to it) and is checked the way its validators will check it, so
// generation stays byte-identical across runs.

// schemaExampleLiteral returns the HCL literal used as a placeholder for a
// primitive schema in generated configuration text, honoring the constraints
// the validator emitters derive from it: const, enum and not (OneOf/NoneOf),
// all bounds, multipleOf, the length and the pattern. An unconstrained schema
// gets the same placeholder as primitiveExampleValue. So does one whose
// constraints no value is found for, such as contradictory ones.
func schemaExampleLiteral(s ir.SchemaIR) string {
	if values := exampleValues(s, 1); len(values) > 0 {
		return exampleLiteral(values[0])
	}
	return primitiveExampleValue(s.Type)
}

// exampleLiteral returns the HCL literal of a value that exampleValues returns.
func exampleLiteral(value any) string {
	switch v := value.(type) {
	case string:
		return hclString(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return formatFloatLiteral(v)
	default:
		return fmt.Sprint(v)
	}
}

// exampleValues returns up to n different values that the validators of a
// primitive schema accept, the best example first. They are strings, int64s,
// float64s or bools, depending on the type.
func exampleValues(s ir.SchemaIR, n int) []any {
	switch s.Type {
	case ir.TypeString:
		return anySlice(stringExamples(s, "example", n))
	case ir.TypeInt:
		return anySlice(intExamples(s, 0, n))
	case ir.TypeFloat:
		return anySlice(floatExamples(s, 1, n))
	case ir.TypeBool:
		return anySlice(boolExamples(s, n))
	}
	return nil
}

func anySlice[T any](values []T) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

// exampleVariants returns n copies of s for the elements of a list or set. The
// elements of a set have to differ, so each copy only allows another value. For
// objects, that is the value of one attribute. There are fewer copies if that
// is not possible.
func exampleVariants(s ir.SchemaIR, n int, distinct bool) []ir.SchemaIR {
	if n < 2 || !distinct {
		return slices.Repeat([]ir.SchemaIR{s}, n)
	}
	pinned := func(s ir.SchemaIR, values []any) []ir.SchemaIR {
		out := make([]ir.SchemaIR, len(values))
		for i, value := range values {
			out[i] = s
			out[i].Const = &value
		}
		return out
	}
	if schema.IsPrimitiveSchema(s) {
		return pinned(s, exampleValues(s, n))
	}
	body := schema.ExampleBody(s).Attributes
	best := []ir.SchemaIR{s}
	for _, required := range []bool{true, false} {
		for i, attr := range body {
			if attr.Required != required || !includeInExample(attr) || !schema.IsPrimitiveSchema(attr.Schema) || len(best) == n {
				continue
			}
			if values := exampleValues(attr.Schema, n); len(values) > len(best) {
				best = nil
				for _, variant := range pinned(attr.Schema, values) {
					element := s
					element.Attributes = slices.Clone(s.Attributes)
					element.Attributes[i].Schema = variant
					best = append(best, element)
				}
			}
		}
	}
	return best
}

// stringPlaceholderDictionary lists realistic placeholder values in increasing
// length. When a schema's minLength exceeds the generic "example" placeholder,
// the shortest entry satisfying the length window is used instead of growing
// "example" by cycling it, which produced typo-like values such as
// password = "examplee" for minLength: 8.
var stringPlaceholderDictionary = []string{
	"example-value",
	"example-placeholder",
	"example-placeholder-value",
}

// stringExamples returns up to n different strings that the validators of s
// accept, starting with the example of the specification, or else def, if it is
// one of them. Const and enum leave no other
// values. Otherwise, the candidates are the example of the specification,
// realistic placeholders, the deterministic pattern candidates, and strings
// built from the pattern.
func stringExamples(s ir.SchemaIR, def string, n int) []string {
	var out []string
	add := func(v string) {
		if len(out) < n && !slices.Contains(out, v) && stringAllowed(s, v) {
			out = append(out, v)
		}
	}
	if s.Const != nil {
		if v, ok := (*s.Const).(string); ok && n > 0 {
			return []string{v}
		}
	}
	if members := stringEnumMembers(s); len(members) > 0 {
		for _, v := range exampleFirst(s, members) {
			add(v)
		}
		if len(out) == 0 && n > 0 {
			return members[:1] // the constraints contradict each other
		}
		return out
	}
	if v, ok := s.Example.(string); ok && v != "" && len(v) <= maxExampleLength {
		add(v)
	}
	if s.MinLength != nil && *s.MinLength > len([]rune(def)) {
		for _, v := range stringPlaceholderDictionary {
			add(v)
		}
	}
	add(adjustStringLength(def, s.MinLength, s.MaxLength))
	if s.Pattern != "" {
		for _, v := range patternCandidates {
			add(v)
		}
		for _, v := range patternExamples(s, n) {
			add(v)
		}
	}
	for i := 2; i <= n+1 && len(out) < n; i++ {
		v := []rune(adjustStringLength(fmt.Sprintf("%s-%d", def, i), s.MinLength, nil))
		if s.MaxLength != nil && len(v) > *s.MaxLength {
			v = v[len(v)-max(*s.MaxLength, 0):] // the number is at the end
		}
		add(string(v))
	}
	return out
}

// maxExampleLength is the length up to which examples of a specification are
// used as placeholders. Longer ones, such as whole documents, only hide the
// rest of a configuration.
const maxExampleLength = 200

// exampleFirst returns members with the example of s first, if it is one.
func exampleFirst(s ir.SchemaIR, members []string) []string {
	if example, ok := s.Example.(string); ok && slices.Contains(members, example) {
		return append([]string{example}, members...)
	}
	return members
}

// stringAllowed reports whether the validators of s accept v.
func stringAllowed(s ir.SchemaIR, v string) bool {
	if s.Not != nil && (slices.Contains(stringEnumMembers(*s.Not), v) || s.Not.Const != nil && *s.Not.Const == any(v)) {
		return false
	}
	return stringLengthSatisfied(v, s.MinLength, s.MaxLength) && (s.Pattern == "" || patternMatches(s.Pattern, v))
}

// intExamples returns up to n different integers that the validators of s
// accept: those that const or enum leave, or else the multiples that are next to
// def and inside the bounds.
func intExamples(s ir.SchemaIR, def int64, n int) []int64 {
	var out []int64
	limits := s.IntegerRange()
	add := func(v int64) {
		inRange := limits.Empty || (limits.Min == nil || v >= *limits.Min) && (limits.Max == nil || v <= *limits.Max)
		step := s.IntegerMultipleOf()
		if len(out) < n && inRange && (step <= 1 || v%step == 0) && !isForbidden(s, v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	if s.Const != nil {
		if v, ok := ir.IntegralValue(*s.Const); ok && n > 0 {
			return []int64{v}
		}
		return nil
	}
	if members := integralEnumMembers(s); len(members) > 0 {
		example, ok := ir.IntegralValue(s.Example)
		if ok && slices.Contains(members, example) {
			add(example)
		}
		for _, v := range members {
			add(v)
		}
		if len(out) == 0 && n > 0 {
			return members[:1] // the constraints contradict each other
		}
		return out
	}
	if v, ok := ir.IntegralValue(s.Example); ok {
		add(v)
	}
	for _, v := range intCandidates(s, limits, def, n) {
		add(v)
	}
	return out
}

// intCandidates returns the multiples of multipleOf next to def or, if that is
// outside the limits, to the nearest limit: first upwards, then downwards.
func intCandidates(s ir.SchemaIR, limits ir.IntegerRange, def int64, n int) []int64 {
	start := def
	if !limits.Empty && limits.Min != nil {
		start = max(start, *limits.Min)
	}
	if !limits.Empty && limits.Max != nil {
		start = min(start, *limits.Max)
	}
	step := big.NewInt(max(s.IntegerMultipleOf(), 1))
	first := big.NewInt(snapUpToMultiple(start, step.Int64()))
	var out []int64
	for _, direction := range []int64{1, -1} {
		// Forbidden values are skipped, so there can be more steps than values.
		for i := range int64(n + 1 + forbiddenCount(s)) {
			v := new(big.Int).Mul(step, big.NewInt(direction*i))
			v.Add(v, first)
			if v.IsInt64() {
				out = append(out, v.Int64())
			}
		}
	}
	return out
}

func forbiddenCount(s ir.SchemaIR) int {
	if s.Not == nil {
		return 0
	}
	return len(s.Not.EnumValues) + len(constValues(*s.Not))
}

// isForbidden reports whether the "not" of s lists the integer n.
func isForbidden(s ir.SchemaIR, n int64) bool {
	return s.Not != nil && slices.ContainsFunc(append(slices.Clone(s.Not.EnumValues), constValues(*s.Not)...), func(v any) bool {
		forbidden, ok := ir.IntegralValue(v)
		return ok && forbidden == n
	})
}

func constValues(s ir.SchemaIR) []any {
	if s.Const == nil {
		return nil
	}
	return []any{*s.Const}
}

// floatExamples returns up to n different numbers that the validators of s
// accept: those that const or enum leave, or else numbers next to def and inside
// the bounds. Like the validators, it compares the decimal numbers that were
// written, because 0.1 times 3 is not 0.3 in floating-point arithmetic.
func floatExamples(s ir.SchemaIR, def float64, n int) []float64 {
	var out []float64
	add := func(v *big.Rat) {
		f, _ := v.Float64()
		if !math.IsInf(f, 0) && len(out) < n && !slices.Contains(out, f) && floatAllowed(s, f) {
			out = append(out, f)
		}
	}
	if s.Const != nil {
		if f, ok := ir.FloatValue(*s.Const); ok && n > 0 {
			return []float64{f}
		}
		return nil
	}
	example, hasExample := ir.FloatValue(s.Example)
	if members := floatEnumMembers(s); len(members) > 0 {
		if hasExample && slices.Contains(members, example) {
			add(decimal(example))
		}
		for _, f := range members {
			add(decimal(f))
		}
		if len(out) == 0 && n > 0 {
			return members[:1] // the constraints contradict each other
		}
		return out
	}

	if hasExample && !math.IsInf(example, 0) && !math.IsNaN(example) {
		add(decimal(example))
	}
	step := new(big.Rat)
	if factor, ok := ir.FiniteFloat(s.MultipleOf); ok && factor > 0 {
		step = decimal(factor)
	}
	for _, v := range floatCandidates(s, def, n) {
		for _, multiple := range nearMultiples(v, step) {
			add(multiple)
		}
	}
	if len(out) > 0 {
		// Further away, one step at a time.
		if step.Sign() == 0 {
			step.SetInt64(1)
		}
		first := decimal(out[0])
		for range n {
			first = new(big.Rat).Add(first, step)
			add(first)
		}
	}
	return out
}

// floatCandidates returns numbers to choose examples from: def, the bounds, the
// numbers next to them and numbers between them.
func floatCandidates(s ir.SchemaIR, def float64, n int) []*big.Rat {
	one := big.NewRat(1, 1)
	candidates := []*big.Rat{decimal(def)}
	lower, hasLower := bound(1, s.Minimum, s.ExclusiveMinimum)
	upper, hasUpper := bound(-1, s.Maximum, s.ExclusiveMaximum)
	if hasLower {
		candidates = append(candidates, lower, new(big.Rat).Add(lower, one))
	}
	if hasUpper {
		candidates = append(candidates, upper, new(big.Rat).Sub(upper, one))
	}
	if hasLower && hasUpper {
		// Split what is between the bounds evenly.
		width := new(big.Rat).Sub(upper, lower)
		for parts := 2; parts <= n+1; parts++ {
			for i := 1; i < parts; i++ {
				part := new(big.Rat).Mul(width, big.NewRat(int64(i), int64(parts)))
				candidates = append(candidates, part.Add(part, lower))
			}
		}
	}
	return candidates
}

// nearMultiples returns the multiples of step next to v, starting with v itself
// if it is one and then upwards. If step is 0, every number is a multiple.
func nearMultiples(v, step *big.Rat) []*big.Rat {
	if step.Sign() == 0 {
		return []*big.Rat{v}
	}
	quotient := new(big.Rat).Quo(v, step)
	floor := new(big.Int).Div(quotient.Num(), quotient.Denom()) // rounds down, as the divisor is positive
	offsets := []int64{1, 0, -1}
	if quotient.IsInt() {
		offsets = []int64{0, 1, -1}
	}
	multiples := make([]*big.Rat, len(offsets))
	for i, offset := range offsets {
		k := new(big.Int).Add(floor, big.NewInt(offset))
		multiples[i] = new(big.Rat).Mul(new(big.Rat).SetInt(k), step)
	}
	return multiples
}

// bound returns the tightest of the limits, which are lower ones if sign is 1,
// and upper ones if it is -1.
func bound(sign int, limits ...*json.Number) (*big.Rat, bool) {
	var tightest *big.Rat
	for _, limit := range limits {
		if f, ok := ir.FiniteFloat(limit); ok {
			if v := decimal(f); tightest == nil || v.Cmp(tightest) == sign {
				tightest = v
			}
		}
	}
	return tightest, tightest != nil
}

// decimal returns the shortest decimal number that f is the nearest float64 of.
func decimal(f float64) *big.Rat {
	r, ok := new(big.Rat).SetString(strconv.FormatFloat(f, 'g', -1, 64))
	if !ok {
		return new(big.Rat)
	}
	return r
}

// floatAllowed reports whether the validators of s accept f.
func floatAllowed(s ir.SchemaIR, f float64) bool {
	for _, limit := range []struct {
		n       *json.Number
		sign    int // of f minus the limit
		orEqual bool
	}{{s.Minimum, 1, true}, {s.ExclusiveMinimum, 1, false}, {s.Maximum, -1, true}, {s.ExclusiveMaximum, -1, false}} {
		if n, ok := ir.FiniteFloat(limit.n); ok {
			if c := cmp.Compare(f, n); c != limit.sign && (c != 0 || !limit.orEqual) {
				return false
			}
		}
	}
	if factor, ok := ir.FiniteFloat(s.MultipleOf); ok && factor > 0 && !new(big.Rat).Quo(decimal(f), decimal(factor)).IsInt() {
		return false
	}
	if s.Not == nil {
		return true
	}
	return !slices.ContainsFunc(append(slices.Clone(s.Not.EnumValues), constValues(*s.Not)...), func(v any) bool {
		forbidden, ok := ir.FloatValue(v)
		return ok && forbidden == f
	})
}

// boolExamples returns up to n different values that const, enum and not leave.
func boolExamples(s ir.SchemaIR, n int) []bool {
	allowed := boolEnumMembers(s)
	if s.Const != nil {
		if b, ok := (*s.Const).(bool); ok {
			allowed = []bool{b}
		}
	}
	if len(allowed) == 0 {
		allowed = []bool{true, false}
	}
	if example, ok := s.Example.(bool); ok && slices.Contains(allowed, example) {
		allowed = append([]bool{example}, allowed...)
	}
	var out []bool
	for _, b := range allowed {
		forbidden := s.Not != nil && slices.Contains(append(slices.Clone(s.Not.EnumValues), constValues(*s.Not)...), any(b))
		if len(out) < n && !forbidden && !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out
}

// acceptanceParamPair returns the raw (unquoted) create and updated values for
// the acceptance test's parameterized attribute — the attribute the update step
// varies to exercise a real change. Both values must satisfy the schema's
// validators and differ from each other, so an attribute whose constraints pin
// a single value (const, a one-member enum, a degenerate numeric range) or
// whose pattern admits no second deterministic candidate reports ok=false:
// such an attribute is skipped as a mutation target and the lifecycle test
// keeps its create/import/destroy steps.
func acceptanceParamPair(s ir.SchemaIR) (create, updated string, ok bool) {
	switch s.Type {
	case ir.TypeString:
		return stringParamPair(s)
	case ir.TypeInt:
		return intParamPair(s)
	case ir.TypeFloat:
		return floatParamPair(s)
	case ir.TypeBool:
		return boolParamPair(s)
	}
	return "", "", false
}

// stringParamPair varies a string attribute between the create placeholder and
// "updated", or between the first two examples when the validators reject that.
func stringParamPair(s ir.SchemaIR) (string, string, bool) {
	values := stringExamples(s, "example", 2)
	if len(values) == 0 {
		return "", "", false
	}
	if len(allowedStrings(s)) == 0 {
		updated := adjustStringLength("updated", s.MinLength, s.MaxLength)
		if updated != values[0] && stringAllowed(s, updated) {
			return values[0], updated, true
		}
	}
	if len(values) < 2 {
		return "", "", false
	}
	return values[0], values[1], true
}

// allowedStrings returns the strings that const and enum leave, if any.
func allowedStrings(s ir.SchemaIR) []string {
	if s.Const != nil {
		if v, ok := (*s.Const).(string); ok {
			return []string{v}
		}
	}
	return stringEnumMembers(s)
}

// intParamPair varies an integer attribute between the first two examples,
// preferably 1 and 2.
func intParamPair(s ir.SchemaIR) (string, string, bool) {
	values := intExamples(s, 1, 2)
	if len(values) < 2 {
		return "", "", false
	}
	return strconv.FormatInt(values[0], 10), strconv.FormatInt(values[1], 10), true
}

// floatParamPair varies a float attribute between the example and 2.0, or the
// second example when the validators reject that.
func floatParamPair(s ir.SchemaIR) (string, string, bool) {
	values := floatExamples(s, 1, 2)
	if len(values) < 2 {
		return "", "", false
	}
	if s.Const == nil && len(floatEnumMembers(s)) == 0 && values[0] != 2 && floatAllowed(s, 2) {
		values[1] = 2
	}
	return formatFloatLiteral(values[0]), formatFloatLiteral(values[1]), true
}

// boolParamPair varies a bool attribute between the values that are left.
func boolParamPair(s ir.SchemaIR) (string, string, bool) {
	values := boolExamples(s, 2)
	if len(values) < 2 {
		return "", "", false
	}
	return strconv.FormatBool(values[0]), strconv.FormatBool(values[1]), true
}

// patternCandidates are the deterministic strings tried (in order) when a
// pattern constraint rejects the default placeholder. They cover the common
// shapes seen in specs — lowercase/uppercase/mixed, digit and separator
// suffixes — without attempting general regex synthesis. The first match wins
// so output stays byte-identical across runs. The trailing entries extend the
// coverage to the shapes telecom and network specs use for identifier
// attributes: "*" as an explicit wildcard value (accepted alongside digit runs
// by patterns like ^([*]|[0-9]{6,15})|([0-9]{0,14}[*])$), fixed-length digit
// runs, hex runs, dotted decimals, and hex-with-prefix compounds. They are
// appended after the original candidates so patterns the original list already
// satisfied keep byte-identical output; only patterns that previously found no
// match (and whose generated examples therefore violated the generated
// RegexMatches validator) change value.
var patternCandidates = []string{
	"example", "Example", "EXAMPLE", "example1", "Example1", "EXAMPLE1",
	"example-1", "example_1", "abc", "Abc", "ABC", "abc1", "Abc1", "ABC1",
	"abc-1", "ABC-1", "a1", "A1", "0", "1", "123", "1234",
	"*", "123456", "12345678901234", "a1b2c3", "a1b2c3d4", "a1b2c3d4e",
	"a1b2c3d4e5f6a7b8c9d0e1f2", "123.45", "123.45.0xabcd",
}

// patternMatches reports whether v satisfies the ECMA regex pattern, treating
// an invalid pattern as a non-match so example selection defers to the other
// constraints (the validator emitter panics loudly on an invalid pattern at
// generation time, so an invalid pattern never reaches a generated provider).
func patternMatches(pattern, v string) bool {
	matched, err := regexp.MatchString(pattern, v)
	return err == nil && matched
}

// adjustStringLength grows or truncates v (rune-safe) into the minLength/
// maxLength window so the LengthAtLeast/LengthAtMost/LengthBetween validators
// accept it. Growth cycles the original value; a window that admits no length
// (minLength > maxLength, an invalid spec) is left to the validators to
// surface.
func adjustStringLength(v string, minLen, maxLen *int) string {
	if maxLen != nil && *maxLen >= 0 {
		if r := []rune(v); len(r) > *maxLen {
			v = string(r[:*maxLen])
		}
	}
	if minLen != nil && *minLen > 0 {
		r := []rune(v)
		if len(r) > 0 && len(r) < *minLen {
			base := r
			for len(r) < *minLen {
				r = append(r, base...)
			}
			v = string(r[:*minLen])
		}
	}
	return v
}

// stringLengthSatisfied reports whether v already fits the length window
// (used to filter pattern candidates, which are not adjusted).
func stringLengthSatisfied(v string, minLen, maxLen *int) bool {
	n := len([]rune(v))
	if minLen != nil && n < *minLen {
		return false
	}
	if maxLen != nil && n > *maxLen {
		return false
	}
	return true
}

// snapUpToMultiple returns the smallest multiple of m that is greater than or
// equal to v, for a positive divisor m, matching how an
// Int64MultipleOfValidator rejects any non-multiple regardless of sign. Go's
// integer division truncates toward zero, which already rounds a negative v up
// to the next multiple (−6/5 → −1, −1·5 = −5 ≥ −6).
func snapUpToMultiple(v, m int64) int64 {
	if m <= 0 || v%m == 0 {
		return v
	}
	q := v / m
	if v < 0 {
		return q * m
	}
	return (q + 1) * m
}

// formatFloatLiteral renders a float placeholder the way primitiveExampleValue
// does ("1.0"): a whole value keeps one decimal place, anything else uses the
// shortest round-trippable form. An unconstrained schema therefore keeps its
// existing literal byte-for-byte.
func formatFloatLiteral(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatFloat(v, 'f', 1, 64)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// stringEnumMembers returns the schema's enum members that are strings, in
// spec order — the exact member set stringvalidator.OneOf validates against.
func stringEnumMembers(s ir.SchemaIR) []string {
	out := make([]string, 0, len(s.EnumValues))
	for _, v := range s.EnumValues {
		if str, ok := v.(string); ok {
			out = append(out, str)
		}
	}
	return out
}

// integralEnumMembers returns the schema's enum members that coerce to whole
// int64 values, in spec order — the member set int64validator.OneOf uses.
func integralEnumMembers(s ir.SchemaIR) []int64 {
	out := make([]int64, 0, len(s.EnumValues))
	for _, v := range s.EnumValues {
		if n, ok := ir.IntegralValue(v); ok {
			out = append(out, n)
		}
	}
	return out
}

// floatEnumMembers returns the schema's enum members that are numbers, in spec
// order — the member set float64validator.OneOf uses.
func floatEnumMembers(s ir.SchemaIR) []float64 {
	out := make([]float64, 0, len(s.EnumValues))
	for _, v := range s.EnumValues {
		if f, ok := ir.FloatValue(v); ok {
			out = append(out, f)
		}
	}
	return out
}

// boolEnumMembers returns the schema's enum members that are booleans, in
// spec order.
func boolEnumMembers(s ir.SchemaIR) []bool {
	out := make([]bool, 0, len(s.EnumValues))
	for _, v := range s.EnumValues {
		if b, ok := v.(bool); ok {
			out = append(out, b)
		}
	}
	return out
}
