package ir

// ListResourceIR describes a Terraform list resource used by terraform query
// to search for and stream resource identities.
//
// Struct-typed fields (ConfigSchema, ListMapping, IdentitySchema) are
// serialized unconditionally; encoding/json treats `omitempty` as a no-op on
// non-pointer struct values, so the tag is omitted here rather than
// misleadingly implying empty values drop. ResourceSchema is a pointer and
// retains `omitempty`.
type ListResourceIR struct {
	Name        string `json:"name"`
	FullName    string `json:"full_name,omitempty"`
	TypeName    string `json:"type_name,omitempty"`
	Description string `json:"description,omitempty"`
	// Docs is what else the documentation page says.
	Docs           DocsIR             `json:"docs,omitzero"`
	ConfigSchema   ObjectSchemaIR     `json:"config_schema"`
	ListMapping    OperationMappingIR `json:"list_mapping"`
	IdentitySchema ObjectSchemaIR     `json:"identity_schema"`
	ResourceSchema *ObjectSchemaIR    `json:"resource_schema,omitempty"`
	// Pagination is how the list operation's pages are read.
	Pagination *PaginationIR `json:"pagination,omitempty"`
	// PaginationOverride holds the settings generator.yaml has for this list
	// resource alone. Pagination already includes them; they are kept apart so
	// that a regenerated generator.yaml repeats them and nothing else.
	PaginationOverride *PaginationIR `json:"pagination_override,omitempty"`
	SourceOperation    string        `json:"source_operation,omitempty"`
	// CollectionPath records the OpenAPI path of the collection endpoint the
	// list resource was inferred from. Metadata only — never emitted into
	// generated code; it pairs a list resource with the managed resource
	// inferred from the same CRUD group so the two can share a type name.
	CollectionPath string `json:"collection_path,omitempty"`
	// Registerable records whether the provider can register this list
	// resource. The framework requires every registered ListResource type name
	// to equal a managed resource type name, so nothing is generated for a list
	// resource without a paired managed resource.
	Registerable bool `json:"registerable,omitempty"`
	// UnmarkableSensitiveAttrs records the wire names of string-typed
	// attributes whose names indicate a secret but that the list schema
	// cannot mark Sensitive (the experimental list/schema package has no
	// Sensitive support). The generator renders a doc-page admonition from
	// this list so practitioners see that the values surface in `terraform
	// query` output.
	UnmarkableSensitiveAttrs []string `json:"unmarkable_sensitive_attrs,omitempty"`
}
