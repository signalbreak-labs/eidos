package ir

// EphemeralResourceIR describes a Terraform ephemeral resource: a temporary
// value that is never persisted to state or plan files.
//
// Struct-typed fields (ConfigSchema, ResultSchema, OpenMapping) are serialized
// unconditionally; encoding/json treats `omitempty` as a no-op on non-pointer
// struct values, so the tag is omitted here rather than misleadingly implying
// empty values drop. RenewMapping/CloseMapping are pointers and retain
// `omitempty`.
//
// HasRenew and HasClose are convenience flags that duplicate the nil-ness of
// RenewMapping/CloseMapping. The invariant is HasRenew == (RenewMapping != nil)
// and HasClose == (CloseMapping != nil): producers (transformer, api handler)
// set the pointer and the flag together. The generator implements Renew and
// Close when there is a mapping whose request it can send. The mapping pointer
// is the source of truth, and ValidateProviderIR reports a flag that disagrees
// with it.
type EphemeralResourceIR struct {
	Name        string `json:"name"`
	FullName    string `json:"full_name,omitempty"`
	TypeName    string `json:"type_name,omitempty"`
	Description string `json:"description,omitempty"`
	// Docs is what else the documentation page says.
	Docs            DocsIR              `json:"docs,omitzero"`
	ConfigSchema    ObjectSchemaIR      `json:"config_schema"`
	ResultSchema    ObjectSchemaIR      `json:"result_schema"`
	OpenMapping     OperationMappingIR  `json:"open_mapping"`
	RenewMapping    *OperationMappingIR `json:"renew_mapping,omitempty"`
	CloseMapping    *OperationMappingIR `json:"close_mapping,omitempty"`
	HasRenew        bool                `json:"has_renew,omitempty"`
	HasClose        bool                `json:"has_close,omitempty"`
	SourceOperation string              `json:"source_operation,omitempty"`
}
