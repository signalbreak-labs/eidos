package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)
import (
	path "github.com/hashicorp/terraform-plugin-framework/path"
	resource "github.com/hashicorp/terraform-plugin-framework/resource"
	identityschema "github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	schema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	planmodifier "github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	stringplanmodifier "github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	types "github.com/hashicorp/terraform-plugin-framework/types"
	client "github.com/mycloud/terraform-provider-mycloud/internal/client"
)

// Compile-time interface assertions.
var (
	_ resource.Resource                = (*WorkspaceResource)(nil)
	_ resource.ResourceWithIdentity    = (*WorkspaceResource)(nil)
	_ resource.ResourceWithImportState = (*WorkspaceResource)(nil)
	_ resource.ResourceWithConfigure   = (*WorkspaceResource)(nil)
)

// WorkspaceResource is the generated Terraform managed resource implementation.
type WorkspaceResource struct {
	client *client.Client
}

// WorkspaceResourceModel describes the Terraform state and plan shape for WorkspaceResource.
type WorkspaceResourceModel struct {
	ApiVersion types.String `tfsdk:"api_version" jsonname:"apiVersion"`
	Kind       types.String `tfsdk:"kind"`
	Labels     types.Map    `tfsdk:"labels"`
	Name       types.String `tfsdk:"name"`
	Status     types.Object `tfsdk:"status"`
}

// Metadata returns the resource type name.
func (r *WorkspaceResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "mycloud_workspace"
}

// Schema returns the Terraform schema for this resource.
func (r *WorkspaceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{MarkdownDescription: "Create a Workspace", Attributes: map[string]schema.Attribute{"api_version": schema.StringAttribute{Optional: true, Computed: true}, "kind": schema.StringAttribute{Optional: true, Computed: true}, "labels": schema.MapAttribute{Optional: true, Computed: true, ElementType: types.StringType}, "name": schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}}, "status": schema.SingleNestedAttribute{Optional: true, Computed: true, Attributes: map[string]schema.Attribute{"phase": schema.StringAttribute{Optional: true, Computed: true}}}}}
}

// IdentitySchema returns the resource identity schema shared with the paired list resource.
func (r *WorkspaceResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{"name": identityschema.StringAttribute{RequiredForImport: true}}}
}

// Create provisions the remote resource and stores the resulting state.
func (r *WorkspaceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan WorkspaceResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	created := r.createRemote(ctx, &plan, resp)
	if !created {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), plan.Name)...)
}

// createRemote sends the create request and fills the unknown values of plan from the response. It returns true when the API accepted the request, also when there are errors: the object exists then, and plan is its state.
func (r *WorkspaceResource) createRemote(ctx context.Context, plan *WorkspaceResourceModel, resp *resource.CreateResponse) (created bool) {
	if r.client == nil {
		resp.Diagnostics.AddError("Client Not Configured", "The API client was not set on the resource. The provider Configure method must run before resource operations; this is a bug in the generated provider.")
		return
	}
	body, err := modelToJSONMap(&plan)
	if err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_workspace", fmt.Sprintf("Could not build request body: %s", err))
		return
	}
	payload, err := json.Marshal(body)
	if err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_workspace", fmt.Sprintf("Could not encode request body: %s", err))
		return
	}
	reqPath := "/workspaces"
	httpReq, err := r.client.NewRequest(ctx, http.MethodPost, reqPath, bytes.NewReader(payload))
	if err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_workspace", fmt.Sprintf("Could not build request: %s", err))
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpResp, err := r.client.Do(httpReq)
	if err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_workspace", fmt.Sprintf("Could not send request: %s", err))
		return
	}
	defer httpResp.Body.Close()
	if !(httpResp.StatusCode >= 200 && httpResp.StatusCode < 300) {
		apiErr, err := client.NewAPIError(httpResp)
		if err != nil {
			resp.Diagnostics.AddError("Error creating mycloud_workspace", fmt.Sprintf("Could not read error response: %s", err))
			return
		}
		resp.Diagnostics.AddError("Error creating mycloud_workspace", apiErr.Error())
		return
	}
	created = true
	value, err := decodeBody(httpResp.Body)
	if err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_workspace", fmt.Sprintf("The API accepted the request, but its response is not valid. Could not decode response body: %s", err))
	}
	data, _, err := selectObject(value, false, "")
	if err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_workspace", fmt.Sprintf("The API accepted the request, but its response is not the expected one. Could not decode response body: %s", err))
	}
	if err := settleModel(plan, nil, data); err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_workspace", fmt.Sprintf("The API accepted the request, but parts of its response do not match the schema. Could not map response to state: %s", err))
	}
	return
}

// Read refreshes the Terraform state with the latest remote values.
func (r *WorkspaceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state WorkspaceResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	removed := r.readRemote(ctx, &state, resp)
	if removed {
		resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), state.Name)...)
		resp.State.RemoveResource(ctx)
		return
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), state.Name)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// readRemote sends the read request and updates state from the response. It returns removed=true when the object does not exist anymore.
func (r *WorkspaceResource) readRemote(ctx context.Context, state *WorkspaceResourceModel, resp *resource.ReadResponse) (removed bool) {
	if r.client == nil {
		resp.Diagnostics.AddError("Client Not Configured", "The API client was not set on the resource. The provider Configure method must run before resource operations; this is a bug in the generated provider.")
		return
	}
	if missingValue(state.Name) {
		resp.Diagnostics.AddError("Error reading mycloud_workspace", noAddress("name", "/workspaces/{name}"))
		return
	}
	reqPath := "/workspaces/{name}"
	reqPath = strings.ReplaceAll(reqPath, "{name}", url.PathEscape(state.Name.ValueString()))
	httpReq, err := r.client.NewRequest(ctx, http.MethodGet, reqPath, nil)
	if err != nil {
		resp.Diagnostics.AddError("Error reading mycloud_workspace", fmt.Sprintf("Could not build request: %s", err))
		return
	}
	httpResp, err := r.client.Do(httpReq)
	if err != nil {
		resp.Diagnostics.AddError("Error reading mycloud_workspace", fmt.Sprintf("Could not send request: %s", err))
		return
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusNotFound {
		removed = true
		return
	}
	if !(httpResp.StatusCode == 200) {
		apiErr, err := client.NewAPIError(httpResp)
		if err != nil {
			resp.Diagnostics.AddError("Error reading mycloud_workspace", fmt.Sprintf("Could not read error response: %s", err))
			return
		}
		resp.Diagnostics.AddError("Error reading mycloud_workspace", apiErr.Error())
		return
	}
	value, err := decodeBody(httpResp.Body)
	if err != nil {
		resp.Diagnostics.AddError("Error reading mycloud_workspace", fmt.Sprintf("Could not decode response body: %s", err))
		return
	}
	data, found, err := selectObject(value, false, state.Name.ValueString(), "name")
	if err != nil {
		resp.Diagnostics.AddError("Error reading mycloud_workspace", fmt.Sprintf("Could not decode response body: %s", err))
		return
	}
	if !found {
		removed = true
		return
	}
	if err := readModel(state, data); err != nil {
		resp.Diagnostics.AddError("Error reading mycloud_workspace", fmt.Sprintf("Could not map response to state: %s", err))
		return
	}
	return
}

// Update modifies the remote resource to match the desired plan.
func (r *WorkspaceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan WorkspaceResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	var state WorkspaceResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	updated := r.updateRemote(ctx, &plan, &state, resp)
	if !updated {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("name"), plan.Name)...)
}

// updateRemote sends the update request for the object in state, and fills the unknown values of plan from the response and state. It returns true when the API accepted the request, also when there are errors: plan is the new state then.
func (r *WorkspaceResource) updateRemote(ctx context.Context, plan *WorkspaceResourceModel, state *WorkspaceResourceModel, resp *resource.UpdateResponse) (updated bool) {
	if r.client == nil {
		resp.Diagnostics.AddError("Client Not Configured", "The API client was not set on the resource. The provider Configure method must run before resource operations; this is a bug in the generated provider.")
		return
	}
	input := *plan
	if err := fillModel(&input, state); err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_workspace", fmt.Sprintf("Could not build request body: %s", err))
		return
	}
	if missingValue(state.Name) {
		resp.Diagnostics.AddError("Error updating mycloud_workspace", noAddress("name", "/workspaces/{name}"))
		return
	}
	body, err := modelToJSONMap(&input)
	if err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_workspace", fmt.Sprintf("Could not build request body: %s", err))
		return
	}
	payload, err := json.Marshal(body)
	if err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_workspace", fmt.Sprintf("Could not encode request body: %s", err))
		return
	}
	reqPath := "/workspaces/{name}"
	reqPath = strings.ReplaceAll(reqPath, "{name}", url.PathEscape(state.Name.ValueString()))
	httpReq, err := r.client.NewRequest(ctx, http.MethodPut, reqPath, bytes.NewReader(payload))
	if err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_workspace", fmt.Sprintf("Could not build request: %s", err))
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpResp, err := r.client.Do(httpReq)
	if err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_workspace", fmt.Sprintf("Could not send request: %s", err))
		return
	}
	defer httpResp.Body.Close()
	if !(httpResp.StatusCode >= 200 && httpResp.StatusCode < 300) {
		apiErr, err := client.NewAPIError(httpResp)
		if err != nil {
			resp.Diagnostics.AddError("Error updating mycloud_workspace", fmt.Sprintf("Could not read error response: %s", err))
			return
		}
		resp.Diagnostics.AddError("Error updating mycloud_workspace", apiErr.Error())
		return
	}
	updated = true
	value, err := decodeBody(httpResp.Body)
	if err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_workspace", fmt.Sprintf("The API accepted the request, but its response is not valid. Could not decode response body: %s", err))
	}
	data, _, err := selectObject(value, false, "")
	if err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_workspace", fmt.Sprintf("The API accepted the request, but its response is not the expected one. Could not decode response body: %s", err))
	}
	if err := settleModel(plan, state, data); err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_workspace", fmt.Sprintf("The API accepted the request, but parts of its response do not match the schema. Could not map response to state: %s", err))
	}
	return
}

// Delete destroys the remote resource.
func (r *WorkspaceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state WorkspaceResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.deleteRemote(ctx, &state, resp)
}

// deleteRemote sends the delete request. An object that does not exist anymore counts as deleted.
func (r *WorkspaceResource) deleteRemote(ctx context.Context, state *WorkspaceResourceModel, resp *resource.DeleteResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Client Not Configured", "The API client was not set on the resource. The provider Configure method must run before resource operations; this is a bug in the generated provider.")
		return
	}
	if missingValue(state.Name) {
		resp.Diagnostics.AddError("Error deleting mycloud_workspace", noAddress("name", "/workspaces/{name}"))
		return
	}
	reqPath := "/workspaces/{name}"
	reqPath = strings.ReplaceAll(reqPath, "{name}", url.PathEscape(state.Name.ValueString()))
	httpReq, err := r.client.NewRequest(ctx, http.MethodDelete, reqPath, nil)
	if err != nil {
		resp.Diagnostics.AddError("Error deleting mycloud_workspace", fmt.Sprintf("Could not build request: %s", err))
		return
	}
	httpResp, err := r.client.Do(httpReq)
	if err != nil {
		resp.Diagnostics.AddError("Error deleting mycloud_workspace", fmt.Sprintf("Could not send request: %s", err))
		return
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusNotFound {
		return
	}
	if !(httpResp.StatusCode >= 200 && httpResp.StatusCode < 300) {
		apiErr, err := client.NewAPIError(httpResp)
		if err != nil {
			resp.Diagnostics.AddError("Error deleting mycloud_workspace", fmt.Sprintf("Could not read error response: %s", err))
			return
		}
		resp.Diagnostics.AddError("Error deleting mycloud_workspace", apiErr.Error())
		return
	}
}

// Configure stores the API client supplied by the provider.
func (r *WorkspaceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Resource Configure Type", fmt.Sprintf("Expected *client.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData))
		return
	}
	r.client = c
}

// ImportState imports an existing remote resource into Terraform state.
func (r *WorkspaceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" && req.Identity != nil {
		var importIdentityName types.String
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("name"), &importIdentityName)...)
		if resp.Diagnostics.HasError() {
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), importIdentityName)...)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), req.ID)...)
}
