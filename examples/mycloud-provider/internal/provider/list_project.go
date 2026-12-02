package provider

import (
	"context"
	"fmt"
	"iter"
	"net/http"
	"net/url"
	"strings"
)
import (
	diag "github.com/hashicorp/terraform-plugin-framework/diag"
	list "github.com/hashicorp/terraform-plugin-framework/list"
	listschema "github.com/hashicorp/terraform-plugin-framework/list/schema"
	resource "github.com/hashicorp/terraform-plugin-framework/resource"
	types "github.com/hashicorp/terraform-plugin-framework/types"
	client "github.com/mycloud/terraform-provider-mycloud/internal/client"
)

// Compile-time interface assertion.
var _ list.ListResource = (*ProjectListResource)(nil)
var _ list.ListResourceWithConfigure = (*ProjectListResource)(nil)

// ProjectListResource is the generated Terraform list resource implementation.
type ProjectListResource struct {
	client *client.Client
}

// ProjectListResourceModel describes the mycloud_project list filter configuration shape.
type ProjectListResourceModel struct {
	Organization types.String `tfsdk:"organization"`
}

// NewProjectListResource returns a new instance of the generated list resource.
func NewProjectListResource() list.ListResource {
	return &ProjectListResource{}
}

// Metadata returns the list resource type name.
func (l *ProjectListResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "mycloud_project"
}

// ListResourceConfigSchema returns the list resource config schema.
func (l *ProjectListResource) ListResourceConfigSchema(_ context.Context, _ list.ListResourceSchemaRequest, resp *list.ListResourceSchemaResponse) {
	resp.Schema = listschema.Schema{MarkdownDescription: "List organization projects", Attributes: map[string]listschema.Attribute{"organization": listschema.StringAttribute{Required: true}}}
}

// List streams matching resource instances for terraform query.
func (l *ProjectListResource) List(ctx context.Context, req list.ListRequest, stream *list.ListResultsStream) {
	stream.Results = func(push func(list.ListResult) bool) {
		if l.client == nil {
			push(list.ListResult{Diagnostics: diag.Diagnostics{diag.NewErrorDiagnostic("Client Not Configured", "The API client was not set on the list resource. The provider Configure method must run before list operations; this is a bug in the generated provider.")}})
			return
		}
		var config ProjectListResourceModel
		if diags := req.Config.Get(ctx, &config); diags.HasError() {
			push(list.ListResult{Diagnostics: diags})
			return
		}
		objects := listedObjects{configured: map[string]string{"organization": "organization"}, config: &config, properties: map[string][]string{"project": {"project"}}, resource: func() any {
			return &ProjectResourceModel{}
		}, attributes: map[string]string{"organization": "organization", "project": "project"}}
		objects.push(ctx, req, "Error listing mycloud_project", l.listRemote(ctx, &config), push)
	}
}

// listRemote returns the items of the list. It requests each page when its first item is needed.
func (l *ProjectListResource) listRemote(ctx context.Context, config *ProjectListResourceModel) iter.Seq2[any, error] {
	reqPath := "/organizations/{organization}/projects"
	reqPath = strings.ReplaceAll(reqPath, "{organization}", url.PathEscape(config.Organization.ValueString()))
	params := url.Values{}
	newRequest := func(ctx context.Context) (*http.Request, error) {
		return l.client.NewRequest(ctx, http.MethodGet, reqPath, nil)
	}
	return listedItems(l.client.ListPages(ctx, params, newRequest, client.Pagination{Style: client.PaginationStyleNone}), "")
}

// Configure stores the API client supplied by the provider.
func (l *ProjectListResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected List Resource Configure Type", fmt.Sprintf("Expected *client.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData))
		return
	}
	l.client = c
}
