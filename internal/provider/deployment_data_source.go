package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/devttyx/terraform-provider-akash/internal/akash"
)

var (
	_ datasource.DataSource              = (*deploymentDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*deploymentDataSource)(nil)
)

type deploymentDataSource struct {
	client *akash.Client
}

func newDeploymentDataSource() datasource.DataSource {
	return &deploymentDataSource{}
}

func (d *deploymentDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_deployment"
}

// deploymentAttributes is the read-only surface of a deployment: the resource's
// computed fields, minus sdl and deposit, which the ordinary read never
// refreshes. dseq is supplied by the caller because it is a required input on
// the single lookup and part of the payload in the list.
func deploymentAttributes(dseq schema.Attribute) map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"dseq": dseq,
		"selected_provider": schema.StringAttribute{
			MarkdownDescription: "Address of the provider holding the lease.",
			Computed:            true,
		},
		"gseq": schema.Int64Attribute{
			MarkdownDescription: "Group sequence number of the lease.",
			Computed:            true,
		},
		"oseq": schema.Int64Attribute{
			MarkdownDescription: "Order sequence number of the lease.",
			Computed:            true,
		},
		"lease_id": schema.StringAttribute{
			MarkdownDescription: "The lease's full identity, `dseq/gseq/oseq/provider`.",
			Computed:            true,
		},
		"price": schema.StringAttribute{
			MarkdownDescription: "The leased price per block, as an amount and a denom.",
			Computed:            true,
		},
		"status": schema.StringAttribute{
			MarkdownDescription: "Deployment state as the API reports it, `active` or `closed`.",
			Computed:            true,
		},
		"ready_replicas": schema.Int64Attribute{
			MarkdownDescription: "Total ready replicas across every reported service.",
			Computed:            true,
		},
		"endpoint": schema.StringAttribute{
			MarkdownDescription: "First endpoint, or null when no service is exposed. A bare hostname with no scheme.",
			Computed:            true,
		},
		"endpoints": schema.ListAttribute{
			MarkdownDescription: "Every endpoint the deployment's services report, as bare hostnames with no scheme.",
			ElementType:         types.StringType,
			Computed:            true,
		},
	}
}

func (d *deploymentDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads one Akash deployment by its sequence number. `sdl` is absent because the API never returns it.",
		Attributes: deploymentAttributes(schema.StringAttribute{
			MarkdownDescription: "The on-chain deployment sequence number to look up.",
			Required:            true,
		}),
	}
}

// deploymentDataModel mirrors deploymentAttributes.
type deploymentDataModel struct {
	Dseq             types.String `tfsdk:"dseq"`
	SelectedProvider types.String `tfsdk:"selected_provider"`
	Gseq             types.Int64  `tfsdk:"gseq"`
	Oseq             types.Int64  `tfsdk:"oseq"`
	LeaseID          types.String `tfsdk:"lease_id"`
	Price            types.String `tfsdk:"price"`
	Status           types.String `tfsdk:"status"`
	ReadyReplicas    types.Int64  `tfsdk:"ready_replicas"`
	Endpoint         types.String `tfsdk:"endpoint"`
	Endpoints        types.List   `tfsdk:"endpoints"`
}

// refresh borrows the resource's own mapping rather than repeating it, so a
// data source and a managed resource can never disagree about what a status
// payload means.
func (m *deploymentDataModel) refresh(ctx context.Context, dseq string, s *akash.DeploymentStatus) diag.Diagnostics {
	var full deploymentModel
	diags := full.refresh(ctx, dseq, s)

	*m = deploymentDataModel{
		Dseq:             full.Dseq,
		SelectedProvider: full.SelectedProvider,
		Gseq:             full.Gseq,
		Oseq:             full.Oseq,
		LeaseID:          full.LeaseID,
		Price:            full.Price,
		Status:           full.Status,
		ReadyReplicas:    full.ReadyReplicas,
		Endpoint:         full.Endpoint,
		Endpoints:        full.Endpoints,
	}
	return diags
}

func (d *deploymentDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = dataSourceClient(req, &resp.Diagnostics)
}

// dataSourceClient unwraps the client the provider block built. Configure is
// called with no data during validate, which is not an error.
func dataSourceClient(req datasource.ConfigureRequest, diags *diag.Diagnostics) *akash.Client {
	if req.ProviderData == nil {
		return nil
	}
	client, ok := req.ProviderData.(*akash.Client)
	if !ok {
		diags.AddError("Unexpected provider data",
			fmt.Sprintf("Expected *akash.Client, got %T. This is a bug in the provider.", req.ProviderData))
		return nil
	}
	return client
}

func (d *deploymentDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config deploymentDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	dseq := config.Dseq.ValueString()
	status, err := d.client.GetDeployment(ctx, dseq)
	if err != nil {
		resp.Diagnostics.AddError("Deployment could not be read", fmt.Sprintf("Deployment %s: %s", dseq, err))
		return
	}

	var out deploymentDataModel
	resp.Diagnostics.Append(out.refresh(ctx, dseq, status)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}
