package transformer

// cloneOperation returns an isolated copy of an Operation pointer suitable for
// use by inferred data sources and list resources. The returned Operation has
// its own Parameters, ResponseHeaders, and Extensions slices/maps, while
// RequestSchema and ResponseSchema pointers are shared with the input. It
// returns nil when the input is nil.
func cloneOperation(op *Operation) *Operation {
	if op == nil {
		return nil
	}
	c := *op
	if len(c.Parameters) > 0 {
		c.Parameters = append([]Parameter(nil), c.Parameters...)
	}
	if len(c.ResponseHeaders) > 0 {
		c.ResponseHeaders = append([]string(nil), c.ResponseHeaders...)
	}
	if len(c.Extensions) > 0 {
		// Copy into a fresh map before reassigning c.Extensions; reassigning
		// first would make the range iterate the new (empty) map and silently
		// drop every extension.
		copied := make(map[string]any, len(c.Extensions))
		for k, v := range c.Extensions {
			copied[k] = v
		}
		c.Extensions = copied
	}
	return &c
}
