package ir

// DocsIR is additional information for the documentation page of a construct or
// of the provider.
type DocsIR struct {
	// Subcategory groups the page with others in the Terraform Registry. It is
	// the first tag of the operation.
	Subcategory string `json:"subcategory,omitempty"`
	// SeeAlso is the external documentation.
	SeeAlso *LinkIR `json:"see_also,omitempty"`
}

// LinkIR is a link to an http or https URL.
type LinkIR struct {
	URL         string `json:"url"`
	Description string `json:"description,omitempty"`
}
