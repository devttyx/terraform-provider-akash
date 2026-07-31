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

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &akashProvider{version: version}
	}
}

func (p *akashProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "akash"
	resp.Version = p.version
}

const apiKeyEnvVar = "AKASH_CONSOLE_API_KEY"

const (
	defaultEndpoint    = "https://console-api.akash.network"
	defaultHTTPTimeout = 30 * time.Second
)

func (p *akashProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Use the Akash provider to create and manage Akash Network deployments through the Akash Console API and its managed wallet.\n\n" +
			"Configure credentials with the `" + apiKeyEnvVar + "` environment variable where possible. The `api_key` argument is available for " +
			"non-interactive systems, but environment variables keep secrets out of Terraform configuration.\n\n" +
			"Deployments spend real money from Console credits while leases are open. `terraform apply` can create funded deployments, and " +
			"`terraform destroy` closes leases managed by Terraform. If an apply is interrupted or fails after a deployment is created, " +
			"check the Akash Console for any reported `dseq` before retrying.",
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
