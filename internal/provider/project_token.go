package provider

import (
	"context"
	"errors"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type projectTokenResource struct {
	client *Client
}

type projectTokenModel struct {
	ID      types.String `tfsdk:"id"`
	Project types.String `tfsdk:"project"`
	Name    types.String `tfsdk:"name"`
	Token   types.String `tfsdk:"token"`
}

type devToken struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Project *string `json:"project"`
}

func newProjectTokenResource() resource.Resource {
	return &projectTokenResource{}
}

func (r *projectTokenResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project_token"
}

func (r *projectTokenResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A developer token that can only deploy one project's file, for a service repository's CI.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"project": schema.StringAttribute{
				Description:   "The project, declared in the cluster file under [projects.<name>].",
				Required:      true,
				PlanModifiers: replace,
			},
			"name": schema.StringAttribute{
				Description:   "What the token is for, shown in Settings.",
				Required:      true,
				PlanModifiers: replace,
			},
			"token": schema.StringAttribute{
				Description:   "The token. The cluster only shows it once, so it lives in Terraform state.",
				Computed:      true,
				Sensitive:     true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *projectTokenResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if client, ok := clientFrom(req.ProviderData); ok {
		r.client = client
	}
}

func (r *projectTokenResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectTokenModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var made struct {
		Token  devToken `json:"token"`
		Secret string   `json:"secret"`
	}
	body := map[string]string{"name": plan.Name.ValueString(), "project": plan.Project.ValueString()}
	if err := r.client.do(ctx, http.MethodPost, "/api/dev/tokens", body, &made); err != nil {
		resp.Diagnostics.AddError("Couldn't make the token", err.Error())
		return
	}
	plan.ID = types.StringValue(made.Token.ID)
	plan.Token = types.StringValue(made.Secret)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectTokenResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectTokenModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var tokens []devToken
	if err := r.client.do(ctx, http.MethodGet, "/api/dev/tokens", nil, &tokens); err != nil {
		resp.Diagnostics.AddError("Couldn't read the tokens", err.Error())
		return
	}
	for _, token := range tokens {
		if token.ID == state.ID.ValueString() {
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

func (r *projectTokenResource) Update(context.Context, resource.UpdateRequest, *resource.UpdateResponse) {
}

func (r *projectTokenResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectTokenModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.do(ctx, http.MethodDelete, "/api/dev/tokens/"+escape(state.ID.ValueString()), nil, nil)
	var apiErr *APIError
	if err != nil && !(errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound) {
		resp.Diagnostics.AddError("Couldn't revoke the token", err.Error())
	}
}
