package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)
import (
	path "github.com/hashicorp/terraform-plugin-framework/path"
	resource "github.com/hashicorp/terraform-plugin-framework/resource"
	identityschema "github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	schema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	int64planmodifier "github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	planmodifier "github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	stringplanmodifier "github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	types "github.com/hashicorp/terraform-plugin-framework/types"
	client "github.com/mycloud/terraform-provider-mycloud/internal/client"
)

// Compile-time interface assertions.
var (
	_ resource.Resource                = (*ProjectResource)(nil)
	_ resource.ResourceWithIdentity    = (*ProjectResource)(nil)
	_ resource.ResourceWithImportState = (*ProjectResource)(nil)
	_ resource.ResourceWithConfigure   = (*ProjectResource)(nil)
)

// ProjectResource is the generated Terraform managed resource implementation.
type ProjectResource struct {
	client *client.Client
}

// ProjectResourceModel describes the Terraform state and plan shape for ProjectResource.
type ProjectResourceModel struct {
	DefaultBranch types.String `tfsdk:"default_branch"`
	Description   types.String `tfsdk:"description"`
	FullName      types.String `tfsdk:"full_name"`
	HtmlUrl       types.String `tfsdk:"html_url"`
	Id            types.Int64  `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	Organization  types.String `tfsdk:"organization"`
	Private       types.Bool   `tfsdk:"private"`
	Project       types.String `tfsdk:"project"`
}

// Metadata returns the resource type name.
func (r *ProjectResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "mycloud_project"
}

// Schema returns the Terraform schema for this resource.
func (r *ProjectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{MarkdownDescription: "Create an organization project", Attributes: map[string]schema.Attribute{"default_branch": schema.StringAttribute{Optional: true, Computed: true}, "description": schema.StringAttribute{Optional: true, Computed: true}, "full_name": schema.StringAttribute{Optional: true, Computed: true}, "html_url": schema.StringAttribute{Optional: true, Computed: true}, "id": schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown(), int64planmodifier.RequiresReplaceIfConfigured()}}, "name": schema.StringAttribute{Optional: true, Computed: true}, "organization": schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}}, "private": schema.BoolAttribute{Optional: true, Computed: true}, "project": schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplaceIfConfigured()}}}}
}

// IdentitySchema returns the resource identity schema shared with the paired list resource.
func (r *ProjectResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{"organization": identityschema.StringAttribute{RequiredForImport: true}, "project": identityschema.StringAttribute{RequiredForImport: true}}}
}

// Create provisions the remote resource and stores the resulting state.
func (r *ProjectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan ProjectResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	created := r.createRemote(ctx, &plan, resp)
	if !created {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("organization"), plan.Organization)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("project"), plan.Project)...)
}

// createRemote sends the create request and fills the unknown values of plan from the response. It returns true when the API accepted the request, also when there are errors: the object exists then, and plan is its state.
func (r *ProjectResource) createRemote(ctx context.Context, plan *ProjectResourceModel, resp *resource.CreateResponse) (created bool) {
	if r.client == nil {
		resp.Diagnostics.AddError("Client Not Configured", "The API client was not set on the resource. The provider Configure method must run before resource operations; this is a bug in the generated provider.")
		return
	}
	if missingValue(plan.Organization) {
		resp.Diagnostics.AddError("Error creating mycloud_project", noPathValue("organization", "/organizations/{organization}/projects"))
		return
	}
	body, err := modelToJSONMap(&plan)
	if err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_project", fmt.Sprintf("Could not build request body: %s", err))
		return
	}
	payload, err := json.Marshal(body)
	if err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_project", fmt.Sprintf("Could not encode request body: %s", err))
		return
	}
	reqPath := "/organizations/{organization}/projects"
	reqPath = strings.ReplaceAll(reqPath, "{organization}", url.PathEscape(plan.Organization.ValueString()))
	httpReq, err := r.client.NewRequest(ctx, http.MethodPost, reqPath, bytes.NewReader(payload))
	if err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_project", fmt.Sprintf("Could not build request: %s", err))
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpResp, err := r.client.Do(httpReq)
	if err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_project", fmt.Sprintf("Could not send request: %s", err))
		return
	}
	defer httpResp.Body.Close()
	if !(httpResp.StatusCode >= 200 && httpResp.StatusCode < 300) {
		apiErr, err := client.NewAPIError(httpResp)
		if err != nil {
			resp.Diagnostics.AddError("Error creating mycloud_project", fmt.Sprintf("Could not read error response: %s", err))
			return
		}
		resp.Diagnostics.AddError("Error creating mycloud_project", apiErr.Error())
		return
	}
	created = true
	value, err := decodeBody(httpResp.Body)
	if err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_project", fmt.Sprintf("The API accepted the request, but its response is not valid. Could not decode response body: %s", err))
	}
	data, _, err := selectObject(value, false, "")
	if err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_project", fmt.Sprintf("The API accepted the request, but its response is not the expected one. Could not decode response body: %s", err))
	}
	if err := settleModel(plan, nil, data); err != nil {
		resp.Diagnostics.AddError("Error creating mycloud_project", fmt.Sprintf("The API accepted the request, but parts of its response do not match the schema. Could not map response to state: %s", err))
	}
	if missingValue(plan.Project) {
		resp.Diagnostics.AddError("Error creating mycloud_project", "The create response has no value for the attribute \"project\", which identifies the new object. The object was created, but Terraform cannot manage it. Find it in the API, remove this resource from the state with terraform state rm, and import the object.")
	}
	return
}

// Read refreshes the Terraform state with the latest remote values.
func (r *ProjectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state ProjectResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	removed := r.readRemote(ctx, &state, resp)
	if removed {
		resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("organization"), state.Organization)...)
		resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("project"), state.Project)...)
		resp.State.RemoveResource(ctx)
		return
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("organization"), state.Organization)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("project"), state.Project)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// readRemote sends the read request and updates state from the response. It returns removed=true when the object does not exist anymore.
func (r *ProjectResource) readRemote(ctx context.Context, state *ProjectResourceModel, resp *resource.ReadResponse) (removed bool) {
	if r.client == nil {
		resp.Diagnostics.AddError("Client Not Configured", "The API client was not set on the resource. The provider Configure method must run before resource operations; this is a bug in the generated provider.")
		return
	}
	if missingValue(state.Organization) {
		resp.Diagnostics.AddError("Error reading mycloud_project", noAddress("organization", "/organizations/{organization}/projects/{project}"))
		return
	}
	if missingValue(state.Project) {
		resp.Diagnostics.AddError("Error reading mycloud_project", noAddress("project", "/organizations/{organization}/projects/{project}"))
		return
	}
	reqPath := "/organizations/{organization}/projects/{project}"
	reqPath = strings.ReplaceAll(reqPath, "{organization}", url.PathEscape(state.Organization.ValueString()))
	reqPath = strings.ReplaceAll(reqPath, "{project}", url.PathEscape(state.Project.ValueString()))
	httpReq, err := r.client.NewRequest(ctx, http.MethodGet, reqPath, nil)
	if err != nil {
		resp.Diagnostics.AddError("Error reading mycloud_project", fmt.Sprintf("Could not build request: %s", err))
		return
	}
	httpResp, err := r.client.Do(httpReq)
	if err != nil {
		resp.Diagnostics.AddError("Error reading mycloud_project", fmt.Sprintf("Could not send request: %s", err))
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
			resp.Diagnostics.AddError("Error reading mycloud_project", fmt.Sprintf("Could not read error response: %s", err))
			return
		}
		resp.Diagnostics.AddError("Error reading mycloud_project", apiErr.Error())
		return
	}
	value, err := decodeBody(httpResp.Body)
	if err != nil {
		resp.Diagnostics.AddError("Error reading mycloud_project", fmt.Sprintf("Could not decode response body: %s", err))
		return
	}
	data, found, err := selectObject(value, false, strconv.FormatInt(state.Id.ValueInt64(), 10), "id")
	if err != nil {
		resp.Diagnostics.AddError("Error reading mycloud_project", fmt.Sprintf("Could not decode response body: %s", err))
		return
	}
	if !found {
		removed = true
		return
	}
	if err := readModel(state, data); err != nil {
		resp.Diagnostics.AddError("Error reading mycloud_project", fmt.Sprintf("Could not map response to state: %s", err))
		return
	}
	return
}

// Update modifies the remote resource to match the desired plan.
func (r *ProjectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan ProjectResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	var state ProjectResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	updated := r.updateRemote(ctx, &plan, &state, resp)
	if !updated {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("organization"), plan.Organization)...)
	resp.Diagnostics.Append(resp.Identity.SetAttribute(ctx, path.Root("project"), plan.Project)...)
}

// updateRemote sends the update request for the object in state, and fills the unknown values of plan from the response and state. It returns true when the API accepted the request, also when there are errors: plan is the new state then.
func (r *ProjectResource) updateRemote(ctx context.Context, plan *ProjectResourceModel, state *ProjectResourceModel, resp *resource.UpdateResponse) (updated bool) {
	if r.client == nil {
		resp.Diagnostics.AddError("Client Not Configured", "The API client was not set on the resource. The provider Configure method must run before resource operations; this is a bug in the generated provider.")
		return
	}
	input := *plan
	if err := fillModel(&input, state); err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_project", fmt.Sprintf("Could not build request body: %s", err))
		return
	}
	if missingValue(state.Organization) {
		resp.Diagnostics.AddError("Error updating mycloud_project", noAddress("organization", "/organizations/{organization}/projects/{project}"))
		return
	}
	if missingValue(state.Project) {
		resp.Diagnostics.AddError("Error updating mycloud_project", noAddress("project", "/organizations/{organization}/projects/{project}"))
		return
	}
	body, err := modelToJSONMap(&input)
	if err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_project", fmt.Sprintf("Could not build request body: %s", err))
		return
	}
	payload, err := json.Marshal(body)
	if err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_project", fmt.Sprintf("Could not encode request body: %s", err))
		return
	}
	reqPath := "/organizations/{organization}/projects/{project}"
	reqPath = strings.ReplaceAll(reqPath, "{organization}", url.PathEscape(state.Organization.ValueString()))
	reqPath = strings.ReplaceAll(reqPath, "{project}", url.PathEscape(state.Project.ValueString()))
	httpReq, err := r.client.NewRequest(ctx, http.MethodPatch, reqPath, bytes.NewReader(payload))
	if err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_project", fmt.Sprintf("Could not build request: %s", err))
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpResp, err := r.client.Do(httpReq)
	if err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_project", fmt.Sprintf("Could not send request: %s", err))
		return
	}
	defer httpResp.Body.Close()
	if !(httpResp.StatusCode >= 200 && httpResp.StatusCode < 300) {
		apiErr, err := client.NewAPIError(httpResp)
		if err != nil {
			resp.Diagnostics.AddError("Error updating mycloud_project", fmt.Sprintf("Could not read error response: %s", err))
			return
		}
		resp.Diagnostics.AddError("Error updating mycloud_project", apiErr.Error())
		return
	}
	updated = true
	value, err := decodeBody(httpResp.Body)
	if err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_project", fmt.Sprintf("The API accepted the request, but its response is not valid. Could not decode response body: %s", err))
	}
	data, _, err := selectObject(value, false, "")
	if err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_project", fmt.Sprintf("The API accepted the request, but its response is not the expected one. Could not decode response body: %s", err))
	}
	if err := settleModel(plan, state, data); err != nil {
		resp.Diagnostics.AddError("Error updating mycloud_project", fmt.Sprintf("The API accepted the request, but parts of its response do not match the schema. Could not map response to state: %s", err))
	}
	return
}

// Delete destroys the remote resource.
func (r *ProjectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state ProjectResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.deleteRemote(ctx, &state, resp)
}

// deleteRemote sends the delete request. An object that does not exist anymore counts as deleted.
func (r *ProjectResource) deleteRemote(ctx context.Context, state *ProjectResourceModel, resp *resource.DeleteResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Client Not Configured", "The API client was not set on the resource. The provider Configure method must run before resource operations; this is a bug in the generated provider.")
		return
	}
	if missingValue(state.Organization) {
		resp.Diagnostics.AddError("Error deleting mycloud_project", noAddress("organization", "/organizations/{organization}/projects/{project}"))
		return
	}
	if missingValue(state.Project) {
		resp.Diagnostics.AddError("Error deleting mycloud_project", noAddress("project", "/organizations/{organization}/projects/{project}"))
		return
	}
	reqPath := "/organizations/{organization}/projects/{project}"
	reqPath = strings.ReplaceAll(reqPath, "{organization}", url.PathEscape(state.Organization.ValueString()))
	reqPath = strings.ReplaceAll(reqPath, "{project}", url.PathEscape(state.Project.ValueString()))
	httpReq, err := r.client.NewRequest(ctx, http.MethodDelete, reqPath, nil)
	if err != nil {
		resp.Diagnostics.AddError("Error deleting mycloud_project", fmt.Sprintf("Could not build request: %s", err))
		return
	}
	httpResp, err := r.client.Do(httpReq)
	if err != nil {
		resp.Diagnostics.AddError("Error deleting mycloud_project", fmt.Sprintf("Could not send request: %s", err))
		return
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode == http.StatusNotFound {
		return
	}
	if !(httpResp.StatusCode >= 200 && httpResp.StatusCode < 300) {
		apiErr, err := client.NewAPIError(httpResp)
		if err != nil {
			resp.Diagnostics.AddError("Error deleting mycloud_project", fmt.Sprintf("Could not read error response: %s", err))
			return
		}
		resp.Diagnostics.AddError("Error deleting mycloud_project", apiErr.Error())
		return
	}
}

// Configure stores the API client supplied by the provider.
func (r *ProjectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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
func (r *ProjectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" && req.Identity != nil {
		var importIdentityOrganization types.String
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("organization"), &importIdentityOrganization)...)
		var importIdentityProject types.String
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("project"), &importIdentityProject)...)
		if resp.Diagnostics.HasError() {
			return
		}
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization"), importIdentityOrganization)...)
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project"), importIdentityProject)...)
		return
	}
	projectImportIDParts := strings.Split(req.ID, ":")
	if len(projectImportIDParts) != 2 || slices.Contains(projectImportIDParts, "") {
		resp.Diagnostics.AddError("Unexpected Import Identifier", fmt.Sprintf("Expected import identifier with format \"{organization}:{project}\". Got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization"), projectImportIDParts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project"), projectImportIDParts[1])...)
}
