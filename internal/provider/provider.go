// Package provider implements the Akash Terraform provider.
package provider

import (
	"context"
	"os"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/devttyx/terraform-provider-akash/internal/akash"
)

var _ provider.Provider = (*akashProvider)(nil)

type akashProvider struct {
	version string
}

// New returns a provider factory for the given build version.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &akashProvider{version: version}
	}
}

func (p *akashProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "akash"
	resp.Version = p.version
}

// apiKeyEnvVar is the fallback source for api_key, so the key can stay out of
// the configuration files and out of any state Terraform writes.
const apiKeyEnvVar = "AKASH_CONSOLE_API_KEY"

const (
	defaultEndpoint    = "https://console-api.akash.network"
	defaultHTTPTimeout = 30 * time.Second
)

func (p *akashProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages Akash Network deployments through the Akash Console API and its managed wallet.\n\n" +
			"~> **This provider spends real money.** Every `akash_deployment` funds an on-chain escrow from your Console " +
			"credits and bills against it for as long as the lease is open. `terraform apply` starts the spending and " +
			"`terraform destroy` stops it. If an apply fails partway, check the Akash Console before assuming nothing " +
			"was created — the diagnostics name the `dseq` of anything left running.",
		Attributes: map[string]schema.Attribute{
			"api_key": schema.StringAttribute{
				MarkdownDescription: "Akash Console API key. Falls back to the `" + apiKeyEnvVar + "` environment variable, which is the recommended way to supply it.",
				Optional:            true,
				Sensitive:           true,
			},
			"endpoint": schema.StringAttribute{
				MarkdownDescription: "Console API base URL. Defaults to `" + defaultEndpoint + "`. Must be `https://`; plain `http://` is accepted only for loopback hosts.",
				Optional:            true,
				Validators:          []validator.String{endpointValidator{}},
			},
			"http_timeout": schema.StringAttribute{
				MarkdownDescription: "Per-request HTTP timeout as a Go duration, e.g. `30s`. Defaults to `" + defaultHTTPTimeout.String() + "`. This bounds a single API call, not a deployment's `timeouts` block.",
				Optional:            true,
			},
			"user_agent": schema.StringAttribute{
				MarkdownDescription: "Overrides the `User-Agent` sent to the Console API.",
				Optional:            true,
			},
		},
	}
}

type providerModel struct {
	APIKey      types.String `tfsdk:"api_key"`
	Endpoint    types.String `tfsdk:"endpoint"`
	HTTPTimeout types.String `tfsdk:"http_timeout"`
	UserAgent   types.String `tfsdk:"user_agent"`
}

func (p *akashProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if cfg.APIKey.IsUnknown() {
		// Without this the unknown reads as "" and the user gets a "missing
		// api_key" error for a key they did supply, just not yet.
		resp.Diagnostics.AddAttributeError(path.Root("api_key"), "Unknown API key",
			"api_key is not known at plan time. Set it from a static value or from "+apiKeyEnvVar+" instead of another resource's output.")
		return
	}

	apiKey := cfg.APIKey.ValueString()
	if apiKey == "" {
		apiKey = os.Getenv(apiKeyEnvVar)
	}
	if apiKey == "" {
		resp.Diagnostics.AddAttributeError(path.Root("api_key"), "Missing API key",
			"Set the provider's api_key attribute or the "+apiKeyEnvVar+" environment variable. Keys are issued from the Akash Console.")
		return
	}

	timeout := defaultHTTPTimeout
	if v := cfg.HTTPTimeout.ValueString(); v != "" {
		parsed, err := time.ParseDuration(v)
		if err != nil || parsed <= 0 {
			resp.Diagnostics.AddAttributeError(path.Root("http_timeout"), "Invalid HTTP timeout",
				"http_timeout must be a positive Go duration such as \"30s\", got "+strconv.Quote(v))
			return
		}
		timeout = parsed
	}

	// ponytail: only api_key is checked for unknown. An unknown endpoint,
	// http_timeout or user_agent silently falls back to its default instead of
	// erroring. Upgrade path: the same IsUnknown guard per attribute, worth
	// adding the first time someone wires one of them to a resource output.
	endpoint := cfg.Endpoint.ValueString()
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	userAgent := cfg.UserAgent.ValueString()
	if userAgent == "" {
		userAgent = "terraform-provider-akash/" + p.version
	}

	client := akash.New(endpoint, apiKey, userAgent, timeout)
	resp.ResourceData = client
	resp.DataSourceData = client
}

func (p *akashProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{newDeploymentResource}
}

func (p *akashProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{newDeploymentDataSource, newDeploymentsDataSource, newProvidersDataSource}
}
