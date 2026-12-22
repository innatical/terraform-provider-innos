package provider

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/function"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type innosProvider struct {
	version string
}

type providerModel struct {
	Server      types.String `tfsdk:"server"`
	Token       types.String `tfsdk:"token"`
	Fingerprint types.String `tfsdk:"fingerprint"`
}

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &innosProvider{version: version}
	}
}

func (p *innosProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "innos"
	resp.Version = p.version
}

func (p *innosProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages an innaticalOS cluster: its deploy file, service secrets, tailnet services and database logins.",
		Attributes: map[string]schema.Attribute{
			"server": schema.StringAttribute{
				Description: "The cluster's address, like its Cloud address or https://192.168.1.20:8090. Defaults to INNOS_SERVER.",
				Optional:    true,
			},
			"token": schema.StringAttribute{
				Description: "A developer token from Settings. Defaults to INNOS_TOKEN.",
				Optional:    true,
				Sensitive:   true,
			},
			"fingerprint": schema.StringAttribute{
				Description: "The server certificate's fingerprint from `sudo inn os fingerprint`, needed when you use a server's own address. Defaults to INNOS_FINGERPRINT.",
				Optional:    true,
			},
		},
	}
}

func pick(value types.String, env string) string {
	if !value.IsNull() && !value.IsUnknown() {
		return value.ValueString()
	}
	return os.Getenv(env)
}

func (p *innosProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	client, err := NewClient(
		pick(config.Server, "INNOS_SERVER"),
		pick(config.Token, "INNOS_TOKEN"),
		pick(config.Fingerprint, "INNOS_FINGERPRINT"),
		p.version,
	)
	if err != nil {
		resp.Diagnostics.AddError("Can't connect to the cluster", err.Error())
		return
	}
	resp.ResourceData = client
	resp.DataSourceData = client
}

func (p *innosProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newDeploymentResource,
		newServiceSecretResource,
		newTailnetServiceResource,
		newProjectTokenResource,
	}
}

func (p *innosProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		newDatabaseLoginDataSource,
	}
}

func (p *innosProvider) Functions(_ context.Context) []func() function.Function {
	return []func() function.Function{
		newTomlFunction,
	}
}

func clientFrom(data any) (*Client, bool) {
	client, ok := data.(*Client)
	return client, ok
}
