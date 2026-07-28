package provider

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/devttyx/terraform-provider-akash/internal/akash"
)

var (
	_ datasource.DataSource              = (*providersDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*providersDataSource)(nil)
)

type providersDataSource struct {
	client *akash.Client
}

func newProvidersDataSource() datasource.DataSource {
	return &providersDataSource{}
}

func (d *providersDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_providers"
}

func (d *providersDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists Akash providers. The endpoint ignores query parameters, so every filter is applied here rather than server-side.",
		Attributes: map[string]schema.Attribute{
			"address": schema.StringAttribute{
				MarkdownDescription: "Return only the provider at this address, matched exactly.",
				Optional:            true,
			},
			"region": schema.StringAttribute{
				MarkdownDescription: "Return only providers advertising this `region` attribute, matched exactly. Region metadata is provider-advertised and inconsistent across the network, so a region filter can legitimately return nothing. Providers advertising no region are excluded when this is set.",
				Optional:            true,
			},
			"online": schema.BoolAttribute{
				MarkdownDescription: "Return only providers the API reports as online. Defaults to `true`; roughly 3% of known providers are online, so an unfiltered list would mostly be unusable addresses.",
				Optional:            true,
			},
			"providers": schema.ListNestedAttribute{
				MarkdownDescription: "The matching providers, in the order the API returned them.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"address": schema.StringAttribute{
							MarkdownDescription: "The provider's on-chain address.",
							Computed:            true,
						},
						"host_uri": schema.StringAttribute{
							MarkdownDescription: "The provider's gateway URI.",
							Computed:            true,
						},
						"region": schema.StringAttribute{
							MarkdownDescription: "The provider's advertised `region` attribute, or null. This is the vocabulary SDL placement matches, not the API's geo-IP `ipRegion`.",
							Computed:            true,
						},
						"country": schema.StringAttribute{
							MarkdownDescription: "Geo-IP country code, or null. Advisory only — it is not the placement vocabulary.",
							Computed:            true,
						},
						"online": schema.BoolAttribute{
							MarkdownDescription: "Whether the API's last check reached the provider.",
							Computed:            true,
						},
						"attributes": schema.MapAttribute{
							MarkdownDescription: "Every attribute the provider advertises, verbatim and unnormalised. The escape hatch for everything not modelled above.",
							ElementType:         types.StringType,
							Computed:            true,
						},
					},
				},
			},
		},
	}
}

type providersDataModel struct {
	Address   types.String      `tfsdk:"address"`
	Region    types.String      `tfsdk:"region"`
	Online    types.Bool        `tfsdk:"online"`
	Providers []providerElement `tfsdk:"providers"`
}

type providerElement struct {
	Address    types.String `tfsdk:"address"`
	HostURI    types.String `tfsdk:"host_uri"`
	Region     types.String `tfsdk:"region"`
	Country    types.String `tfsdk:"country"`
	Online     types.Bool   `tfsdk:"online"`
	Attributes types.Map    `tfsdk:"attributes"`
}

// regionAttribute is the attribute key SDL placement matches on.
const regionAttribute = "region"

// nullableString keeps an absent API string as null rather than as an empty
// string, so "not advertised" and "advertised as empty" stay distinguishable.
func nullableString(v string) types.String {
	if v == "" {
		return types.StringNull()
	}
	return types.StringValue(v)
}

func (d *providersDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = dataSourceClient(req, &resp.Diagnostics)
}

func (d *providersDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config providersDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	providers, err := d.client.ListProviders(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Providers could not be listed", err.Error())
		return
	}

	// Data source schemas have no Default, so online-only is applied here.
	onlineOnly := config.Online.IsNull() || config.Online.ValueBool()

	config.Providers = []providerElement{}
	for _, p := range providers {
		if onlineOnly && !p.IsOnline {
			continue
		}
		if !config.Address.IsNull() && p.Owner != config.Address.ValueString() {
			continue
		}
		// A provider advertising no region fails this exactly like a mismatch:
		// a heuristic that silently mislabels a provider is worse than a null.
		if !config.Region.IsNull() && p.Attributes[regionAttribute] != config.Region.ValueString() {
			continue
		}
		attributes, diags := types.MapValueFrom(ctx, types.StringType, p.Attributes)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		config.Providers = append(config.Providers, providerElement{
			Address:    types.StringValue(p.Owner),
			HostURI:    nullableString(p.HostURI),
			Region:     nullableString(p.Attributes[regionAttribute]),
			Country:    nullableString(p.IPCountry),
			Online:     types.BoolValue(p.IsOnline),
			Attributes: attributes,
		})
	}

	if len(config.Providers) == 0 {
		resp.Diagnostics.AddWarning("No provider matched", fmt.Sprintf(
			"None of the %d providers the API returned matched the filters %s. "+
				"Region metadata is advertised by providers themselves and is inconsistent across the network, "+
				"so a region filter can legitimately match nothing.", len(providers), describeFilters(config)))
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

// describeFilters renders the active filters for the no-match warning, so the
// user can see what was actually applied rather than what they think they set.
func describeFilters(config providersDataModel) string {
	active := []string{fmt.Sprintf("online=%t", config.Online.IsNull() || config.Online.ValueBool())}
	if !config.Address.IsNull() {
		active = append(active, "address="+strconv.Quote(config.Address.ValueString()))
	}
	if !config.Region.IsNull() {
		active = append(active, "region="+strconv.Quote(config.Region.ValueString()))
	}
	return strings.Join(active, ", ")
}
