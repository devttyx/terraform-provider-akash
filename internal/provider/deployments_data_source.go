package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/devttyx/terraform-provider-akash/internal/akash"
)

var (
	_ datasource.DataSource              = (*deploymentsDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*deploymentsDataSource)(nil)
)

type deploymentsDataSource struct {
	client *akash.Client
}

func newDeploymentsDataSource() datasource.DataSource {
	return &deploymentsDataSource{}
}

func (d *deploymentsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_deployments"
}

// defaultListLimit is the page size when the caller does not set one. Data
// source schemas have no Default, so it is applied when limit reads null.
const defaultListLimit = 100

func (d *deploymentsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists the deployments the API key's account owns. Closed deployments are excluded by the API and never appear.",
		Attributes: map[string]schema.Attribute{
			"skip": schema.Int64Attribute{
				MarkdownDescription: "Number of deployments to skip. Applied server-side. Defaults to `0`.",
				Optional:            true,
			},
			"limit": schema.Int64Attribute{
				MarkdownDescription: "Maximum number of deployments to return. Applied server-side. Defaults to `100`.",
				Optional:            true,
			},
			"deployments": schema.ListNestedAttribute{
				MarkdownDescription: "One page of deployments, in the order the API returned them.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: deploymentAttributes(schema.StringAttribute{
						MarkdownDescription: "The on-chain deployment sequence number.",
						Computed:            true,
					}),
				},
			},
		},
	}
}

type deploymentsDataModel struct {
	Skip        types.Int64           `tfsdk:"skip"`
	Limit       types.Int64           `tfsdk:"limit"`
	Deployments []deploymentDataModel `tfsdk:"deployments"`
}

func (d *deploymentsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = dataSourceClient(req, &resp.Diagnostics)
}

func (d *deploymentsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config deploymentsDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	limit := config.Limit.ValueInt64()
	if config.Limit.IsNull() {
		limit = defaultListLimit
	}

	page, err := d.client.ListDeployments(ctx, int(config.Skip.ValueInt64()), int(limit))
	if err != nil {
		resp.Diagnostics.AddError("Deployments could not be listed", err.Error())
		return
	}

	config.Deployments = make([]deploymentDataModel, len(page.Deployments))
	for i := range page.Deployments {
		status := page.Deployments[i]
		resp.Diagnostics.Append(config.Deployments[i].refresh(ctx, status.Deployment.ID.Dseq, &status)...)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}
