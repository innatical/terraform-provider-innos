package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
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

const deploymentID = "deployment"

var pollEvery = 3 * time.Second

type deployView struct {
	File   *string `json:"file"`
	Source *struct {
		Kind string `json:"kind"`
	} `json:"source"`
	History []release `json:"history"`
	Vaults  struct {
		Services []struct {
			Service string `json:"service"`
			Own     []struct {
				Name      string `json:"name"`
				UpdatedAt int64  `json:"updated_at"`
			} `json:"own"`
		} `json:"services"`
	} `json:"vaults"`
}

type release struct {
	ID     json.RawMessage `json:"id"`
	Status string          `json:"status"`
	Error  *string         `json:"error"`
}

func (r release) id() string {
	return strings.Trim(string(r.ID), `"`)
}

type planReply struct {
	Plan struct {
		Steps []struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
		} `json:"steps"`
		Notes []struct {
			Service string `json:"service"`
			App     string `json:"app"`
			Text    string `json:"text"`
		} `json:"notes"`
	} `json:"plan"`
}

type deploymentResource struct {
	client *Client
}

type deploymentModel struct {
	ID              types.String `tfsdk:"id"`
	Source          types.String `tfsdk:"source"`
	Name            types.String `tfsdk:"name"`
	Wait            types.Bool   `tfsdk:"wait"`
	WaitTimeout     types.String `tfsdk:"wait_timeout"`
	RemoveOnDestroy types.Bool   `tfsdk:"remove_on_destroy"`
	Release         types.String `tfsdk:"release"`
	Status          types.String `tfsdk:"status"`
}

func newDeploymentResource() resource.Resource {
	return &deploymentResource{}
}

func (r *deploymentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_deployment"
}

func (r *deploymentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The cluster's deploy file. A cluster has one, so use this resource once per cluster. Applying it stops the cluster from deploying from git.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"source": schema.StringAttribute{
				Description: "The deploy file in TOML. Use file(), templatefile() or provider::innos::toml().",
				Required:    true,
			},
			"name": schema.StringAttribute{
				Description: "The file name shown in the Deploy app's history.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("terraform"),
			},
			"wait": schema.BoolAttribute{
				Description: "Wait until the cluster has finished making the changes, and fail if it couldn't.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"wait_timeout": schema.StringAttribute{
				Description: "How long to wait, like 30m.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("30m"),
			},
			"remove_on_destroy": schema.BoolAttribute{
				Description: "Apply an empty deploy file on destroy, which removes every service, database and job it made. Off by default, so destroying only stops Terraform from managing the file.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"release": schema.StringAttribute{
				Description: "The release this file made.",
				Computed:    true,
			},
			"status": schema.StringAttribute{
				Description: "The release's status: deploying, done, failed or replaced.",
				Computed:    true,
			},
		},
	}
}

func (r *deploymentResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if client, ok := clientFrom(req.ProviderData); ok {
		r.client = client
	}
}

func (r *deploymentResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.client == nil {
		return
	}
	var plan deploymentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.Source.IsUnknown() {
		return
	}
	if !req.State.Raw.IsNull() {
		var state deploymentModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if state.Source.Equal(plan.Source) {
			return
		}
	}
	var reply planReply
	err := r.client.do(ctx, http.MethodPost, "/api/dev/deploy/plan", map[string]string{"source": plan.Source.ValueString()}, &reply)
	if err != nil {
		if api, ok := err.(*APIError); ok && len(api.Problems) > 0 {
			for _, problem := range api.Problems {
				summary := "The deploy file has a problem"
				if problem.Service != "" {
					summary = fmt.Sprintf("%s: %s", summary, problem.Service)
				}
				resp.Diagnostics.AddAttributeError(path.Root("source"), summary, problem.Message)
			}
			return
		}
		resp.Diagnostics.AddError("Couldn't plan the deploy file", err.Error())
		return
	}
	var lines []string
	for _, step := range reply.Plan.Steps {
		mark := "~"
		switch step.Kind {
		case "install":
			mark = "+"
		case "remove":
			mark = "-"
		}
		lines = append(lines, fmt.Sprintf("  %s %s", mark, step.Text))
	}
	for _, note := range reply.Plan.Notes {
		who := note.Service
		if who == "" {
			who = note.App
		}
		lines = append(lines, fmt.Sprintf("  ! %s: %s", who, note.Text))
	}
	if len(lines) > 0 {
		resp.Diagnostics.AddWarning("The cluster will make these changes", strings.Join(lines, "\n"))
	}
}

func (r *deploymentResource) apply(ctx context.Context, plan *deploymentModel) error {
	var view deployView
	body := map[string]string{"source": plan.Source.ValueString(), "name": plan.Name.ValueString()}
	if err := r.client.do(ctx, http.MethodPut, "/api/dev/deploy", body, &view); err != nil {
		return err
	}
	if len(view.History) == 0 {
		return fmt.Errorf("the cluster didn't make a release")
	}
	made := view.History[0]
	plan.ID = types.StringValue(deploymentID)
	plan.Release = types.StringValue(made.id())
	plan.Status = types.StringValue(made.Status)
	if !plan.Wait.ValueBool() {
		return nil
	}
	limit, err := time.ParseDuration(plan.WaitTimeout.ValueString())
	if err != nil {
		return fmt.Errorf("wait_timeout isn't a duration: %w", err)
	}
	deadline := time.Now().Add(limit)
	for {
		for _, entry := range view.History {
			if entry.id() != made.id() {
				continue
			}
			plan.Status = types.StringValue(entry.Status)
			switch entry.Status {
			case "done", "replaced":
				return nil
			case "failed":
				reason := "the cluster couldn't finish the release"
				if entry.Error != nil && *entry.Error != "" {
					reason = *entry.Error
				}
				return fmt.Errorf("release %s failed: %s", made.id(), reason)
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("release %s was still deploying after %s; follow it in the Deploy app", made.id(), limit)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollEvery):
		}
		view = deployView{}
		if err := r.client.do(ctx, http.MethodGet, "/api/dev/deploy", nil, &view); err != nil {
			return err
		}
	}
}

func (r *deploymentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan deploymentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.apply(ctx, &plan)
	if plan.ID.IsNull() || plan.ID.IsUnknown() {
		if err != nil {
			resp.Diagnostics.AddError("Couldn't apply the deploy file", err.Error())
		}
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if err != nil {
		resp.Diagnostics.AddError("Couldn't apply the deploy file", err.Error())
	}
}

func (r *deploymentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan deploymentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.apply(ctx, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if err != nil {
		resp.Diagnostics.AddError("Couldn't apply the deploy file", err.Error())
	}
}

func (r *deploymentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state deploymentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var view deployView
	if err := r.client.do(ctx, http.MethodGet, "/api/dev/deploy", nil, &view); err != nil {
		resp.Diagnostics.AddError("Couldn't read the deployment", err.Error())
		return
	}
	if view.File == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.ID = types.StringValue(deploymentID)
	state.Source = types.StringValue(*view.File)
	if view.Source != nil && view.Source.Kind == "git" {
		resp.Diagnostics.AddWarning(
			"The cluster deploys from git",
			"Someone connected git in the Deploy app. Applying this resource uploads the file again and disconnects git.",
		)
	}
	for _, entry := range view.History {
		if entry.id() == state.Release.ValueString() {
			state.Status = types.StringValue(entry.Status)
		}
	}
	if state.Wait.IsNull() {
		state.Wait = types.BoolValue(true)
	}
	if state.WaitTimeout.IsNull() {
		state.WaitTimeout = types.StringValue("30m")
	}
	if state.RemoveOnDestroy.IsNull() {
		state.RemoveOnDestroy = types.BoolValue(false)
	}
	if state.Name.IsNull() {
		state.Name = types.StringValue("terraform")
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *deploymentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state deploymentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !state.RemoveOnDestroy.ValueBool() {
		resp.Diagnostics.AddWarning(
			"The cluster keeps running",
			"Terraform stopped managing the deploy file, but its services, databases and jobs are still there. Set remove_on_destroy to remove them.",
		)
		return
	}
	state.Source = types.StringValue("")
	if err := r.apply(ctx, &state); err != nil {
		resp.Diagnostics.AddError("Couldn't remove the deployment", err.Error())
	}
}

func (r *deploymentResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), deploymentID)...)
}
