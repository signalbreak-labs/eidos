package parser

import (
	"errors"
	"fmt"
)

// Limits controls resource usage during OpenAPI parsing and conversion. Pass a
// modified copy of DefaultLimits to WithLimits; the zero value disables both
// limits.
type Limits struct {
	// MaxDepth is the maximum recursion depth allowed when converting nested
	// schemas on the OpenAPI 3.0.x and 3.1.x paths (v30.go/v31.go), where it is
	// enforced by entering/leaving a budget frame per schema. Depth is measured
	// as the number of nested schema/reference frames entered. A value of zero
	// disables the converter depth limit.
	//
	// The Swagger 2.0 path (ConvertV2) does not enter per-frame budget calls,
	// so MaxDepth is not enforced there; v2 relies on the lexer's structural
	// nesting cap (maxNestingDepth) to bound recursion. Lowering MaxDepth below
	// maxNestingDepth therefore affects only 3.x conversion.
	MaxDepth int

	// MaxMemoryBytes is an approximate memory budget in bytes for the parser.
	// Loading a document charges the estimated size of each AST node, including
	// its source text, before allocating it, so that pathological input fails
	// while it is still small. Conversion charges the whole AST against a new
	// budget, for trees that were not loaded by this package, and 3.x schema
	// conversion adds its frames. The estimate is coarse; treat the limit as a
	// guardrail rather than a precise cap. A value of zero disables the memory
	// budget.
	MaxMemoryBytes int64
}

// DefaultLimits returns sensible parser guardrails. The defaults are large
// enough for normal OpenAPI specs but prevent runaway recursion or OOM on
// pathological input.
func DefaultLimits() Limits {
	return Limits{
		MaxDepth:       1000,
		MaxMemoryBytes: 256 << 20, // 256 MiB
	}
}

// ErrDepthLimitExceeded is returned when the parser exceeds MaxDepth.
var ErrDepthLimitExceeded = errors.New("recursion depth limit exceeded")

// ErrMemoryBudgetExceeded is returned when the parser exceeds MaxMemoryBytes.
var ErrMemoryBudgetExceeded = errors.New("memory budget exceeded")

// Budget tracks resource consumption during a single parse/conversion.
// It is safe to use from a single goroutine only.
type Budget struct {
	Limits
	depth int
	bytes int64
}

// NewBudget creates a fresh budget from the supplied limits.
func NewBudget(l Limits) *Budget {
	return &Budget{Limits: l}
}

// Enter records entry into a recursive frame. If the frame would exceed either
// the depth limit or the memory budget, Enter returns an error and the caller
// must not process the frame.
func (b *Budget) Enter(cost int64) error {
	if b == nil {
		return nil
	}
	b.depth++
	if b.MaxDepth > 0 && b.depth > b.MaxDepth {
		b.depth--
		return fmt.Errorf("%w (depth %d)", ErrDepthLimitExceeded, b.depth)
	}
	if b.MaxMemoryBytes > 0 && b.bytes+cost > b.MaxMemoryBytes {
		b.depth--
		return fmt.Errorf("%w (%d bytes)", ErrMemoryBudgetExceeded, b.bytes+cost)
	}
	b.bytes += cost
	return nil
}

// Leave records exit from a recursive frame. It must be paired with a
// successful Enter.
func (b *Budget) Leave() {
	if b == nil {
		return
	}
	if b.depth > 0 {
		b.depth--
	}
}

// Account adds non-recursive bytes to the budget. It returns an error if the
// budget is exceeded.
func (b *Budget) Account(cost int64) error {
	if b == nil {
		return nil
	}
	if b.MaxMemoryBytes > 0 && b.bytes+cost > b.MaxMemoryBytes {
		return fmt.Errorf("%w (%d bytes)", ErrMemoryBudgetExceeded, b.bytes+cost)
	}
	b.bytes += cost
	return nil
}

// Option configures loading a document (LoadFile and its variants) or
// converting one (ConvertV2, ConvertV30 and ConvertV31).
type Option func(*options)

// ConvertOption is the Option type under its name in converter signatures.
type ConvertOption = Option

type options struct {
	limits Limits
	budget *Budget
}

// WithLimits sets the resource limits for loading or converting a document.
func WithLimits(l Limits) Option {
	return func(o *options) {
		o.limits = l
	}
}

// withBudget charges b instead of a new budget, so that several documents share
// one limit.
func withBudget(b *Budget) Option {
	return func(o *options) {
		o.budget = b
	}
}

// newBudget returns a budget with the limits that opts select.
func newBudget(opts []Option) *Budget {
	o := options{limits: DefaultLimits()}
	for _, opt := range opts {
		opt(&o)
	}
	if o.budget != nil {
		return o.budget
	}
	return NewBudget(o.limits)
}

// budgetExceededDiag returns a diagnostic used when a memory or depth limit is
// exceeded while scanning an OpenAPI document.
func budgetExceededDiag(err error, loc SourceLocation) Diagnostic {
	return Diagnostic{
		Severity:       SeverityError,
		Summary:        "Resource limit reached during schema scan",
		Detail:         err.Error(),
		SourceLocation: &loc,
	}
}

// nodeOverheadBytes is the approximate heap overhead per AST node: the struct
// header, interface/pointer fields, and the SourceLocation. It converts the
// node count produced by estimateNodeMemory into a byte figure comparable to
// Limits.MaxMemoryBytes, so the memory budget can actually fire before real
// memory is exhausted.
const nodeOverheadBytes int64 = 96

// mapEntryBytes and sequenceItemBytes are the sizes of one element in the
// backing array of MapNode.Entries and SequenceNode.Items.
const (
	mapEntryBytes     int64 = 24
	sequenceItemBytes int64 = 16
)

// scalarNodeCost estimates the memory of a scalar node. It includes the raw
// source text, which is usually the dominant cost in string-heavy specs.
func scalarNodeCost(raw string) int64 { return nodeOverheadBytes + int64(len(raw)) }

// estimateNodeMemory returns a rough byte estimate for the heap occupied by the
// AST rooted at n. It sums a per-node overhead plus the raw source text retained
// by scalar nodes, and is used as a coarse memory-budget estimate before
// beginning conversion. The recursion is depth-bounded by maxNestingDepth so a
// pathological (or hand-crafted) tree cannot overflow the estimator itself.
func estimateNodeMemory(n Node) int64 {
	var total int64
	estimateNodeMemoryAt(n, 0, &total)
	return total
}

func estimateNodeMemoryAt(n Node, depth int, total *int64) {
	if n == nil || depth > maxNestingDepth {
		return
	}
	switch v := n.(type) {
	case *MapNode:
		*total += nodeOverheadBytes + int64(len(v.Entries))*mapEntryBytes
		for _, e := range v.Entries {
			// A nil key must not become a non-nil Node interface.
			if e.Key != nil {
				*total += scalarNodeCost(e.Key.Raw)
			}
			estimateNodeMemoryAt(e.Value, depth+1, total)
		}
	case *SequenceNode:
		*total += nodeOverheadBytes + int64(len(v.Items))*sequenceItemBytes
		for _, item := range v.Items {
			estimateNodeMemoryAt(item, depth+1, total)
		}
	case *ScalarNode:
		*total += scalarNodeCost(v.Raw)
	}
}
