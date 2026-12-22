package provider

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type tailnetView struct {
	Services []struct {
		Service  string  `json:"service"`
		Port     *int64  `json:"port"`
		Host     *string `json:"host"`
		LoginURL *string `json:"login_url"`
		State    string  `json:"state"`
		Problem  *string `json:"problem"`
	} `json:"services"`
}

type tailnetServiceResource struct {
	client *Client
}

type tailnetServiceModel struct {
	ID          types.String `tfsdk:"id"`
	Service     types.String `tfsdk:"service"`
	Wait        types.Bool   `tfsdk:"wait"`
	WaitTimeout types.String `tfsdk:"wait_timeout"`
	Host        types.String `tfsdk:"host"`
	Port        types.Int64  `tfsdk:"port"`
	State       types.String `tfsdk:"state"`
	LoginURL    types.String `tfsdk:"login_url"`
	Problem     types.String `tfsdk:"problem"`
}

func newTailnetServiceResource() resource.Resource {
	return &tailnetServiceResource{}
}

func (r *tailnetServiceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_tailnet_service"
}

func (r *tailnetServiceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Puts a service or database on your tailnet as its own device, named after the cluster and the service. Approve it in Tailscale with login_url.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"service": schema.StringAttribute{
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"wait": schema.BoolAttribute{
				Description: "Wait until it's approved in Tailscale and ready, so host is known.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"wait_timeout": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString("15m"),
			},
			"host":      schema.StringAttribute{Computed: true, Description: "Its MagicDNS name once it's ready."},
			"port":      schema.Int64Attribute{Computed: true, Description: "The port a database answers on."},
			"state":     schema.StringAttribute{Computed: true, Description: "starting, needs_login, ready or failed."},
			"login_url": schema.StringAttribute{Computed: true, Sensitive: true, Description: "Open this to approve the device in Tailscale."},
			"problem":   schema.StringAttribute{Computed: true},
		},
	}
}

func (r *tailnetServiceResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if client, ok := clientFrom(req.ProviderData); ok {
		r.client = client
	}
}

func optional(value *string) types.String {
	if value == nil {
		return types.StringNull()
	}
	return types.StringValue(*value)
}

func fill(model *tailnetServiceModel, view *tailnetView) bool {
	for _, named := range view.Services {
		if named.Service != model.Service.ValueString() || named.State == "off" {
			continue
		}
		model.ID = model.Service
		model.Host = optional(named.Host)
		model.LoginURL = optional(named.LoginURL)
		model.Problem = optional(named.Problem)
		model.State = types.StringValue(named.State)
		if named.Port != nil {
			model.Port = types.Int64Value(*named.Port)
		} else {
			model.Port = types.Int64Null()
		}
		return true
	}
	return false
}

func (r *tailnetServiceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan tailnetServiceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var view tailnetView
	if err := r.client.do(ctx, http.MethodPut, "/api/tailscale/services/"+escape(plan.Service.ValueString()), map[string]any{}, &view); err != nil {
		resp.Diagnostics.AddError("Couldn't add the service to the tailnet", err.Error())
		return
	}
	if !fill(&plan, &view) {
		resp.Diagnostics.AddError("Couldn't add the service to the tailnet", "the cluster didn't list it afterwards")
		return
	}
	if plan.Wait.ValueBool() {
		if url := plan.LoginURL.ValueString(); url != "" {
			resp.Diagnostics.AddWarning("Approve the service in Tailscale", fmt.Sprintf("Open %s to add %s to your tailnet.", url, plan.Service.ValueString()))
		}
		if err := r.waitReady(ctx, &plan); err != nil {
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
			resp.Diagnostics.AddError("The service isn't ready on the tailnet", err.Error())
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *tailnetServiceResource) waitReady(ctx context.Context, model *tailnetServiceModel) error {
	limit, err := time.ParseDuration(model.WaitTimeout.ValueString())
	if err != nil {
		return fmt.Errorf("wait_timeout isn't a duration: %w", err)
	}
	deadline := time.Now().Add(limit)
	for model.State.ValueString() != "ready" {
		if time.Now().After(deadline) {
			return fmt.Errorf("%s is %s after %s", model.Service.ValueString(), model.State.ValueString(), limit)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollEvery):
		}
		var view tailnetView
		if err := r.client.do(ctx, http.MethodGet, "/api/tailscale", nil, &view); err != nil {
			return err
		}
		if !fill(model, &view) {
			return fmt.Errorf("%s left the tailnet", model.Service.ValueString())
		}
	}
	return nil
}

func (r *tailnetServiceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state tailnetServiceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var view tailnetView
	if err := r.client.do(ctx, http.MethodGet, "/api/tailscale", nil, &view); err != nil {
		resp.Diagnostics.AddError("Couldn't read the tailnet", err.Error())
		return
	}
	if !fill(&state, &view) {
		resp.State.RemoveResource(ctx)
		return
	}
	if state.Wait.IsNull() {
		state.Wait = types.BoolValue(false)
	}
	if state.WaitTimeout.IsNull() {
		state.WaitTimeout = types.StringValue("15m")
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *tailnetServiceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state tailnetServiceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.Wait, state.WaitTimeout = plan.Wait, plan.WaitTimeout
	if state.Wait.ValueBool() {
		if err := r.waitReady(ctx, &state); err != nil {
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			resp.Diagnostics.AddError("The service isn't ready on the tailnet", err.Error())
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *tailnetServiceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state tailnetServiceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.do(ctx, http.MethodDelete, "/api/tailscale/services/"+escape(state.Service.ValueString()), nil, nil)
	if err != nil && !notFound(err) {
		resp.Diagnostics.AddError("Couldn't remove the service from the tailnet", err.Error())
	}
}

func (r *tailnetServiceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("service"), req.ID)...)
}
