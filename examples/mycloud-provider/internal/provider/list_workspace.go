package provider

import (
	"context"
	"fmt"
	"iter"
	"net/http"
	"net/url"
)
import (
	diag "github.com/hashicorp/terraform-plugin-framework/diag"
	list "github.com/hashicorp/terraform-plugin-framework/list"
	listschema "github.com/hashicorp/terraform-plugin-framework/list/schema"
	resource "github.com/hashicorp/terraform-plugin-framework/resource"
	client "github.com/mycloud/terraform-provider-mycloud/internal/client"
)

// Compile-time interface assertion.
var _ list.ListResource = (*WorkspaceListResource)(nil)
var _ list.ListResourceWithConfigure = (*WorkspaceListResource)(nil)

// WorkspaceListResource is the generated Terraform list resource implementation.
type WorkspaceListResource struct {
	client *client.Client
}

// NewWorkspaceListResource returns a new instance of the generated list resource.
func NewWorkspaceListResource() list.ListResource {
	return &WorkspaceListResource{}
}

// Metadata returns the list resource type name.
func (l *WorkspaceListResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "mycloud_workspace"
}

// ListResourceConfigSchema returns the list resource config schema.
func (l *WorkspaceListResource) ListResourceConfigSchema(_ context.Context, _ list.ListResourceSchemaRequest, resp *list.ListResourceSchemaResponse) {
	resp.Schema = listschema.Schema{MarkdownDescription: "List Workspaces"}
}

// List streams matching resource instances for terraform query.
func (l *WorkspaceListResource) List(ctx context.Context, req list.ListRequest, stream *list.ListResultsStream) {
	stream.Results = func(push func(list.ListResult) bool) {
		if l.client == nil {
			push(list.ListResult{Diagnostics: diag.Diagnostics{diag.NewErrorDiagnostic("Client Not Configured", "The API client was not set on the list resource. The provider Configure method must run before list operations; this is a bug in the generated provider.")}})
			return
		}
		objects := listedObjects{properties: map[string][]string{"name": {"name"}}, resource: func() any {
			return &WorkspaceResourceModel{}
		}, attributes: map[string]string{"name": "name"}}
		objects.push(ctx, req, "Error listing mycloud_workspace", l.listRemote(ctx), push)
	}
}

// listRemote returns the items of the list. It requests each page when its first item is needed.
func (l *WorkspaceListResource) listRemote(ctx context.Context) iter.Seq2[any, error] {
	reqPath := "/workspaces"
	params := url.Values{}
	newRequest := func(ctx context.Context) (*http.Request, error) {
		return l.client.NewRequest(ctx, http.MethodGet, reqPath, nil)
	}
	return listedItems(l.client.ListPages(ctx, params, newRequest, client.Pagination{Style: client.PaginationStyleNone}), "")
}

// Configure stores the API client supplied by the provider.
func (l *WorkspaceListResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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
