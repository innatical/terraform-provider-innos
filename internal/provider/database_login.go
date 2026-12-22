package provider

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type databaseLoginDataSource struct {
	client *Client
}

type databaseLoginModel struct {
	Database     types.String `tfsdk:"database"`
	Login        types.String `tfsdk:"login"`
	User         types.String `tfsdk:"user"`
	Password     types.String `tfsdk:"password"`
	DatabaseName types.String `tfsdk:"database_name"`
	Access       types.String `tfsdk:"access"`
	Host         types.String `tfsdk:"host"`
	Port         types.Int64  `tfsdk:"port"`
	URL          types.String `tfsdk:"url"`
	CA           types.String `tfsdk:"ca"`
}

func newDatabaseLoginDataSource() datasource.DataSource {
	return &databaseLoginDataSource{}
}

func (d *databaseLoginDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_database_login"
}

func (d *databaseLoginDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "One of a database's own logins, from its logins in the deploy file. host and url are set once the database is on your tailnet.",
		Attributes: map[string]schema.Attribute{
			"database":      schema.StringAttribute{Required: true, Description: "The database's name in the deploy file."},
			"login":         schema.StringAttribute{Required: true},
			"user":          schema.StringAttribute{Computed: true},
			"password":      schema.StringAttribute{Computed: true, Sensitive: true},
			"database_name": schema.StringAttribute{Computed: true, Description: "The database the login opens inside the server."},
			"access":        schema.StringAttribute{Computed: true},
			"host":          schema.StringAttribute{Computed: true},
			"port":          schema.Int64Attribute{Computed: true},
			"url":           schema.StringAttribute{Computed: true, Sensitive: true},
			"ca":            schema.StringAttribute{Computed: true, Description: "The certificate authority to check TLS with."},
		},
	}
}

func (d *databaseLoginDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if client, ok := clientFrom(req.ProviderData); ok {
		d.client = client
	}
}

func (d *databaseLoginDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var model databaseLoginModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var reply struct {
		User     string  `json:"user"`
		Password string  `json:"password"`
		Database string  `json:"database"`
		Access   string  `json:"access"`
		Host     *string `json:"host"`
		Port     int64   `json:"port"`
		URL      *string `json:"url"`
		CA       *string `json:"ca"`
	}
	path := fmt.Sprintf("/api/deploy/databases/%s/logins/%s", escape(model.Database.ValueString()), escape(model.Login.ValueString()))
	if err := d.client.do(ctx, http.MethodGet, path, nil, &reply); err != nil {
		resp.Diagnostics.AddError("Couldn't read the login", err.Error())
		return
	}
	model.User = types.StringValue(reply.User)
	model.Password = types.StringValue(reply.Password)
	model.DatabaseName = types.StringValue(reply.Database)
	model.Access = types.StringValue(reply.Access)
	model.Host = optional(reply.Host)
	model.Port = types.Int64Value(reply.Port)
	model.URL = optional(reply.URL)
	model.CA = optional(reply.CA)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}
