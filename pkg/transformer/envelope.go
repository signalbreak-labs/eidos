package transformer

// KeepRequestFields returns c without the response envelopes that are fields of
// the resource. Whether {"data": {...}} wraps the resource or is the only field
// of it cannot be told from a response alone. If the request has the same
// property, it is a field, except around an object with an id: there the
// request and the response wrap the resource alike.
func (c ResourceCRUD) KeepRequestFields() ResourceCRUD {
	fields := map[string]SchemaSpec{}
	for _, op := range []*Operation{c.Update, c.Create} {
		if op != nil && op.RequestSchema != nil {
			for name, property := range op.RequestSchema.Properties {
				fields[name] = property
			}
		}
	}
	kept := map[*Operation]*Operation{nil: nil}
	for _, op := range []**Operation{&c.Create, &c.Read, &c.Update, &c.FullUpdate, &c.PartialUpdate, &c.Delete, &c.List} {
		if _, done := kept[*op]; !done {
			kept[*op] = *op
			_, isField := fields[(*op).ResponseEnvelope]
			if isField && (*op).EnvelopedResponseSchema != nil && !wrapsIdentified((*op).ResponseSchema) {
				restored := **op
				restored.ResponseSchema, restored.EnvelopedResponseSchema, restored.ResponseEnvelope = restored.EnvelopedResponseSchema, nil, ""
				kept[*op] = &restored
			}
		}
		*op = kept[*op]
	}
	return c
}

// wrapsIdentified reports whether payload is an object with an id.
func wrapsIdentified(payload *SchemaSpec) bool {
	if payload == nil {
		return false
	}
	for name := range payload.Properties {
		if SanitizeAttributeName(name) == "id" {
			return true
		}
	}
	return false
}
