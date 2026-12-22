package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type serviceSecretResource struct {
	client *Client
}

type serviceSecretModel struct {
	ID        types.String `tfsdk:"id"`
	Service   types.String `tfsdk:"service"`
	Name      types.String `tfsdk:"name"`
	Value     types.String `tfsdk:"value"`
	UpdatedAt types.Int64  `tfsdk:"updated_at"`
}

func newServiceSecretResource() resource.Resource {
	return &serviceSecretResource{}
}

func (r *serviceSecretResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service_secret"
}

func (r *serviceSecretResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A secret in a service's own vault, which the service gets when its deploy file lists the name in secrets.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"service": schema.StringAttribute{
				Description:   "The service or job the secret belongs to.",
				Required:      true,
				PlanModifiers: replace,
			},
			"name": schema.StringAttribute{
				Description:   "The secret's name, like DATABASE_PASSWORD.",
				Required:      true,
				PlanModifiers: replace,
			},
			"value": schema.StringAttribute{
				Description: "The secret's value. Terraform sets it again if someone changes it in the Deploy app.",
				Required:    true,
				Sensitive:   true,
			},
			"updated_at": schema.Int64Attribute{
				Description: "When the cluster last saw the value change.",
				Computed:    true,
			},
		},
	}
}

func (r *serviceSecretResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if client, ok := clientFrom(req.ProviderData); ok {
		r.client = client
	}
}

func secretPath(service, name string) string {
	return fmt.Sprintf("/api/deploy/services/%s/secrets/%s", escape(service), escape(name))
}

func findSecret(view *deployView, service, name string) (int64, bool) {
	for _, vault := range view.Vaults.Services {
		if vault.Service != service {
			continue
		}
		for _, own := range vault.Own {
			if own.Name == name {
				return own.UpdatedAt, true
			}
		}
	}
	return 0, false
}

func (r *serviceSecretResource) set(ctx context.Context, model *serviceSecretModel) error {
	var view deployView
	service, name := model.Service.ValueString(), model.Name.ValueString()
	body := map[string]string{"value": model.Value.ValueString()}
	if err := r.client.do(ctx, http.MethodPut, secretPath(service, name), body, &view); err != nil {
		return err
	}
	model.ID = types.StringValue(service + "/" + name)
	updated, _ := findSecret(&view, service, name)
	model.UpdatedAt = types.Int64Value(updated)
	return nil
}

func (r *serviceSecretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan serviceSecretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.set(ctx, &plan); err != nil {
		resp.Diagnostics.AddError("Couldn't set the secret", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *serviceSecretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan serviceSecretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.set(ctx, &plan); err != nil {
		resp.Diagnostics.AddError("Couldn't set the secret", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *serviceSecretResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state serviceSecretModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var view deployView
	if err := r.client.do(ctx, http.MethodGet, "/api/dev/deploy", nil, &view); err != nil {
		resp.Diagnostics.AddError("Couldn't read the secret", err.Error())
		return
	}
	updated, found := findSecret(&view, state.Service.ValueString(), state.Name.ValueString())
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}
	if state.UpdatedAt.IsNull() || state.UpdatedAt.ValueInt64() != updated {
		state.Value = types.StringValue("")
	}
	state.UpdatedAt = types.Int64Value(updated)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *serviceSecretResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state serviceSecretModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.do(ctx, http.MethodDelete, secretPath(state.Service.ValueString(), state.Name.ValueString()), nil, nil)
	if err != nil && !notFound(err) {
		resp.Diagnostics.AddError("Couldn't delete the secret", err.Error())
	}
}

func (r *serviceSecretResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	service, name, ok := strings.Cut(req.ID, "/")
	if !ok || service == "" || name == "" {
		resp.Diagnostics.AddError("Import a secret as service/NAME", fmt.Sprintf("%q isn't service/NAME", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("service"), service)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), name)...)
}
