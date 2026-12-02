package generator

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

func TestBodyDescription_HTML(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"placeholders", "Format: <region>-<zone>, or <a-b />.", `Format: \<region>-\<zone>, or \<a-b />.`},
		{"formatting", `See <a href="/x">the guide</a>,<br>or <B>not</B>.`, `See <a href="/x">the guide</a>,<br>or <B>not</B>.`},
		{"links", "<https://example.com/a> <mailto:a@example.com> <me@example.com>", "<https://example.com/a> <mailto:a@example.com> <me@example.com>"},
		{"scripts", "<script>alert(1)</script>\n<IFRAME src=x>", "\\<script>alert(1)\\</script>\n\\<IFRAME src=x>"},
		{"comparisons", "1 < 2 and a<3 and <>", "1 < 2 and a<3 and <>"},
		{"code", "Use `<name>` or ``<a`b>``.\n```\n<name>\n```", "Use `<name>` or ``<a`b>``.\n```\n<name>\n```"},
		{"tag over several lines", "<name\nattribute>", "\\<name\nattribute>"},
		{"open elements", "<details><summary>More\n<div>\ntext</summary>", "<details><summary>More\n<div>\ntext</summary>\n\n</details>"},
		{"nothing to close", "<p>One\n<p>Two<hr>\n<div/>", "<p>One\n<p>Two<hr>\n<div/>"},
		{"comment", "a <!-- <x> \n <details> --> <y> <!-- <div>", "a <!-- <x> \n <details> --> \\<y> <!-- <div>\n-->"},
		{"open fence", "```json\n<x>", "```json\n<x>\n```"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := bodyDescription(tc.in); got != tc.want {
				t.Errorf("bodyDescription(%q) =\n%q, want\n%q", tc.in, got, tc.want)
			}
		})
	}
}

func TestEscapeDescription_HTMLAndBackslashes(t *testing.T) {
	for in, want := range map[string]string{
		`Format: <region>-<zone>`:     `Format: \<region>-\<zone>`,
		`C:\*`:                        `C:\\\*`,
		`&lt; & &#60; &copy`:          `&amp;lt; & &amp;\#60; &copy`,
		`~~gone~~ ~/.config`:          `\~\~gone\~\~ ~/.config`,
		"a <!-- b":                    `a \<!-- b`,
		"one | two\nthree `x` [y](z)": "one \\| two three \\`x\\` \\[y\\](z)",
	} {
		if got := escapeDescription(in); got != want {
			t.Errorf("escapeDescription(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestDocs_FrontMatterIsPlainText checks the descriptions in the front matter of
// all kinds of pages. The Registry shows them as they are.
func TestDocs_FrontMatterIsPlainText(t *testing.T) {
	const description = "Create a user_group [beta](https://example.com) with `x`.\n\nMore *text*."
	str := ir.SchemaIR{Type: ir.TypeString}
	for _, file := range []File{
		ProviderDocsIndex(ir.ProviderIR{Name: "mycloud", Description: description}),
		ResourceDocsFile(ir.ResourceIR{Name: "pet", TypeName: "mycloud_pet", Description: description}),
		DataSourceDocsFile(ir.DataSourceIR{Name: "pet", TypeName: "mycloud_pet", Description: description}),
		ActionDocsFile(ir.ActionIR{Name: "pet", TypeName: "mycloud_pet", Description: description}),
		EphemeralResourceDocsFile(ir.EphemeralResourceIR{Name: "pet", TypeName: "mycloud_pet", Description: description}),
		ListResourceDocsFile(ir.ListResourceIR{Name: "pet", TypeName: "mycloud_pet", Description: description}),
		FunctionDocsFile(ir.FunctionIR{Name: "pet", Description: description, ReturnType: str}, "mycloud"),
	} {
		got := renderDocs(t, file)
		if want := "description: |-\n  Create a user_group beta with x.\n---\n"; !strings.Contains(got, want) {
			t.Errorf("%s: missing %q\n%s", file.Path, want, got)
		}
		if !strings.Contains(got, "More *text*.") {
			t.Errorf("%s: the body does not have the description\n%s", file.Path, got)
		}
	}
}

// TestDocs_AttributeFlags checks that pages say which attributes are sensitive,
// write-only or deprecated, except where the schema cannot mark them as such.
func TestDocs_AttributeFlags(t *testing.T) {
	str := ir.SchemaIR{Type: ir.TypeString}
	secrets := []ir.AttributeIR{
		{Name: "token", Optional: true, Sensitive: true, Schema: str},
		{Name: "pin", Required: true, Sensitive: true, WriteOnly: true, Schema: str},
		{Name: "old", Optional: true, Deprecated: true, Schema: str},
		{Name: "owners", Optional: true, Schema: ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.List, ElementType: ir.SchemaIR{
			Attributes: []ir.AttributeIR{{Name: "password", Required: true, Sensitive: true, Schema: str}},
		}}}},
	}
	object := ir.ObjectSchemaIR{Attributes: secrets}
	want := []string{
		"* `token` (String, optional, sensitive)", "* `pin` (String, required, sensitive, write-only)",
		"* `old` (String, optional, deprecated)", "* `password` (String, sensitive)",
	}
	for _, file := range []File{
		ProviderDocsIndex(ir.ProviderIR{Name: "mycloud", ConfigSchema: object}),
		ResourceDocsFile(ir.ResourceIR{Name: "pet", TypeName: "mycloud_pet", Schema: object}),
		DataSourceDocsFile(ir.DataSourceIR{Name: "pet", TypeName: "mycloud_pet", Schema: object}),
	} {
		got := renderDocs(t, file)
		for _, row := range want {
			if !strings.Contains(got, row) {
				t.Errorf("%s: missing %q\n%s", file.Path, row, got)
			}
		}
	}
	for _, file := range []File{
		ActionDocsFile(ir.ActionIR{Name: "pet", TypeName: "mycloud_pet", ConfigSchema: object}),
		ListResourceDocsFile(ir.ListResourceIR{Name: "pet", TypeName: "mycloud_pet", ConfigSchema: object}),
	} {
		got := renderDocs(t, file)
		if strings.Contains(got, ", sensitive") || strings.Contains(got, ", write-only") || !strings.Contains(got, "* `old` (String, optional, deprecated)") {
			t.Errorf("%s: wrong flags\n%s", file.Path, got)
		}
	}
	if !secrets[0].Sensitive || !secrets[3].Schema.Collection.ElementType.Attributes[0].Sensitive {
		t.Error("the attributes were changed")
	}
}

func TestDocs_SubcategoryAndLink(t *testing.T) {
	docs := ir.DocsIR{
		Subcategory: "Pets: \"all\"\nevil: true",
		SeeAlso:     &ir.LinkIR{URL: "https://example.com/a_b?c=(d)>", Description: "The *guide*"},
	}
	for _, file := range []File{
		ProviderDocsIndex(ir.ProviderIR{Name: "mycloud", Docs: docs}),
		ResourceDocsFile(ir.ResourceIR{Name: "pet", TypeName: "mycloud_pet", Description: "A pet.", Docs: docs}),
		DataSourceDocsFile(ir.DataSourceIR{Name: "pet", TypeName: "mycloud_pet", Docs: docs}),
		ActionDocsFile(ir.ActionIR{Name: "pet", TypeName: "mycloud_pet", Docs: docs}),
		EphemeralResourceDocsFile(ir.EphemeralResourceIR{Name: "pet", TypeName: "mycloud_pet", Docs: docs}),
		ListResourceDocsFile(ir.ListResourceIR{Name: "pet", TypeName: "mycloud_pet", Docs: docs}),
		FunctionDocsFile(ir.FunctionIR{Name: "pet", ReturnType: ir.SchemaIR{Type: ir.TypeString}, Docs: docs}, "mycloud"),
	} {
		got := renderDocs(t, file)
		for _, want := range []string{
			"\nsubcategory: \"Pets: \\\"all\\\" evil: true\"\n",
			"\nSee also: [The \\*guide\\*](<https://example.com/a_b?c=(d)%3E>)\n",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: missing %q\n%s", file.Path, want, got)
			}
		}
	}
	if got := renderDocs(t, ResourceDocsFile(ir.ResourceIR{Name: "pet"})); !strings.Contains(got, "\nsubcategory: \"\"\n") || strings.Contains(got, "See also") {
		t.Errorf("page without more information:\n%s", got)
	}
}
