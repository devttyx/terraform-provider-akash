package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/float64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/devttyx/terraform-provider-akash/internal/akash"
)

var (
	_ resource.Resource                = (*deploymentResource)(nil)
	_ resource.ResourceWithConfigure   = (*deploymentResource)(nil)
	_ resource.ResourceWithImportState = (*deploymentResource)(nil)
)

type deploymentResource struct {
	client *akash.Client
}

func newDeploymentResource() resource.Resource {
	return &deploymentResource{}
}

// Configure takes the client the provider block built. It is called with no
// data during validate, which is not an error.
func (r *deploymentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*akash.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data",
			fmt.Sprintf("Expected *akash.Client, got %T. This is a bug in the provider.", req.ProviderData))
		return
	}
	r.client = client
}

func (r *deploymentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_deployment"
}

func (r *deploymentResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	// stable marks a computed value that cannot change while the resource is
	// not being replaced, so it can be carried from prior state instead of
	// showing "(known after apply)" on every plan.
	stable := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}

	resp.Schema = schema.Schema{
		MarkdownDescription: "An Akash deployment: an SDL submitted to the network, a bid accepted, and a lease held open against an escrow deposit.\n\n" +
			"~> **This resource costs real money.** Creating it funds an escrow from your Console credits and bills " +
			"against it until the lease is closed. A `closed` deployment is removed from state on the next refresh, " +
			"whether Terraform closed it or the network did.\n\n" +
			"~> **Out-of-band SDL changes are invisible.** The Console API never returns a deployment's SDL, so an " +
			"out-of-band edit — through the Console, or by anyone else holding the key — produces no drift and no plan. " +
			"Terraform reports only what it last applied. If you suspect the running deployment no longer matches this " +
			"configuration, replace it rather than trusting an empty plan.\n\n" +
			"~> **Import cannot recover everything.** `terraform import` and `import {}` adopt a deployment by its " +
			"`dseq` and populate every computed field, and `deposit` is recovered from the escrow. Terraform **cannot " +
			"recover the `sdl`** — the API does not return it — so write it into the configuration before importing. " +
			"The first apply afterwards sends it as an in-place update, never a replacement.\n\n" +
			"~> **Changing `deposit` replaces the deployment.** There is no top-up endpoint; a deposit is accepted only " +
			"when the deployment is created. Topping up through the Console is invisible to Terraform and produces no plan.",
		Attributes: map[string]schema.Attribute{
			"sdl": schema.StringAttribute{
				MarkdownDescription: "The deployment's SDL, as YAML. Validated only for being non-empty and parseable; the API performs the real validation. **Stored in state**, so any secret in its environment variables is stored too.",
				Required:            true,
				Sensitive:           true,
				Validators:          []validator.String{sdlValidator{}},
			},
			"deposit": schema.Float64Attribute{
				MarkdownDescription: "Escrow deposit in ACT (USD-pegged Console credits); `5` becomes `5000000 uact` on chain. There is no top-up endpoint, so **changing this replaces the deployment**.",
				Required:            true,
				PlanModifiers: []planmodifier.Float64{float64planmodifier.RequiresReplaceIf(
					// The deposit is only ever accepted by POST /v1/deployments;
					// PUT takes the SDL alone. Recording an edited value without
					// replacing would claim a deposit that never reached the chain.
					// A null prior is the import case and must be adopted from
					// config silently — replacing there destroys a live deployment.
					func(_ context.Context, req planmodifier.Float64Request, resp *float64planmodifier.RequiresReplaceIfFuncResponse) {
						resp.RequiresReplace = !req.StateValue.IsNull()
					},
					"a changed deposit replaces the deployment",
					"A changed `deposit` replaces the deployment: the Console API accepts a deposit only when the deployment is created.",
				)},
			},

			"provider_address": schema.StringAttribute{
				MarkdownDescription: "Lease only from this provider. Without it the cheapest bid wins, which can pick a different provider each time the deployment is replaced.",
				Optional:            true,
			},
			"max_bid_price": schema.StringAttribute{
				MarkdownDescription: "Reject bids above this price, as an amount and a denom, e.g. `\"1.5uact\"`. Compared literally against the bid's own denom — a mismatched denom is an error, never a conversion. Bids settle in `uact`, even though SDL prices are quoted in `uakt`.",
				Optional:            true,
			},
			"wait_for_ready": schema.BoolAttribute{
				MarkdownDescription: "Wait for every reported service to reach its replica count before the apply completes. Defaults to `true`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"bid_timeout": schema.StringAttribute{
				MarkdownDescription: "How long to wait for a matching bid, as a Go duration. Defaults to `5m`.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(defaultBidTimeout),
			},
			"poll_interval": schema.StringAttribute{
				MarkdownDescription: "How often to poll for bids and for readiness, as a Go duration. Defaults to `10s`.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(defaultPollInterval),
			},

			"id": schema.StringAttribute{
				MarkdownDescription: "The deployment sequence number, same value as `dseq`.",
				Computed:            true,
				PlanModifiers:       stable,
			},
			"dseq": schema.StringAttribute{
				MarkdownDescription: "The on-chain deployment sequence number.",
				Computed:            true,
				PlanModifiers:       stable,
			},
			// Named for the reserved-word rule: Terraform refuses a root attribute
			// called "provider", so GRILL-ME §3's `provider` is `selected_provider`.
			"selected_provider": schema.StringAttribute{
				MarkdownDescription: "Address of the provider holding the lease.",
				Computed:            true,
				PlanModifiers:       stable,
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
				PlanModifiers:       stable,
			},
			"price": schema.StringAttribute{
				MarkdownDescription: "The leased price per block, as an amount and a denom. Fixed for the life of the lease.",
				Computed:            true,
				PlanModifiers:       stable,
			},
			// The rest move while the deployment runs, so they are refreshed
			// every plan rather than carried from state.
			"status": schema.StringAttribute{
				MarkdownDescription: "Deployment state as the API reports it, `active` or `closed`. A closed deployment is removed from state on the next refresh.",
				Computed:            true,
			},
			"ready_replicas": schema.Int64Attribute{
				MarkdownDescription: "Total ready replicas across every reported service.",
				Computed:            true,
			},
			"endpoint": schema.StringAttribute{
				MarkdownDescription: "First endpoint, or null when no service is exposed. A **bare hostname with no scheme** — write `\"https://${akash_deployment.x.endpoint}\"`.",
				Computed:            true,
			},
			"endpoints": schema.ListAttribute{
				MarkdownDescription: "Every endpoint the deployment's services report, as bare hostnames with no scheme.",
				ElementType:         types.StringType,
				Computed:            true,
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Update: true, Delete: true}),
		},
	}
}

// deploymentModel mirrors the schema. The manifest is deliberately absent: it
// is held in memory between create and lease and never written to state.
type deploymentModel struct {
	SDL             types.String  `tfsdk:"sdl"`
	Deposit         types.Float64 `tfsdk:"deposit"`
	ProviderAddress types.String  `tfsdk:"provider_address"`
	MaxBidPrice     types.String  `tfsdk:"max_bid_price"`
	WaitForReady    types.Bool    `tfsdk:"wait_for_ready"`
	BidTimeout      types.String  `tfsdk:"bid_timeout"`
	PollInterval    types.String  `tfsdk:"poll_interval"`

	ID               types.String `tfsdk:"id"`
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

	Timeouts timeouts.Value `tfsdk:"timeouts"`
}

// Timeout defaults. These bound the whole operation including its polling;
// bid_timeout and poll_interval govern the loops inside them.
const (
	defaultCreateTimeout = 30 * time.Minute
	defaultUpdateTimeout = 30 * time.Minute
	defaultDeleteTimeout = 15 * time.Minute
	// closeTimeout bounds the best-effort close after a failed create. It gets
	// its own deadline because the create context is usually already expired.
	closeTimeout = 2 * time.Minute
)

// timeoutAttrTypes mirrors the timeouts block's own attribute types.
var timeoutAttrTypes = map[string]attr.Type{
	"create": types.StringType,
	"update": types.StringType,
	"delete": types.StringType,
}

// Defaults for the client-side polling knobs. They are named so the schema and
// the import path cannot drift apart.
const (
	defaultBidTimeout   = "5m"
	defaultPollInterval = "10s"
)

// stateClosed is the terminal deployment state. It is reported with HTTP 200
// indefinitely — the API never starts 404ing a closed deployment.
const stateClosed = "closed"

// refresh writes every computed field from a status payload. sdl is never
// touched: the API does not return it, so server-side SDL drift is invisible
// by design and re-reading would only ever blank the user's value. deposit is
// left alone too — it is configured, not computed; import derives it instead.
func (m *deploymentModel) refresh(ctx context.Context, dseq string, s *akash.DeploymentStatus) diag.Diagnostics {
	m.ID = types.StringValue(dseq)
	m.Dseq = types.StringValue(dseq)
	m.Status = types.StringValue(s.Deployment.State)

	m.SelectedProvider, m.LeaseID, m.Price = types.StringNull(), types.StringNull(), types.StringNull()
	m.Gseq, m.Oseq = types.Int64Null(), types.Int64Null()
	// ponytail: the first lease wins. v0.1 leases exactly one group, so a
	// multi-group deployment would report only its first. Upgrade path: a
	// nested list attribute once grouped SDLs are supported.
	if len(s.Leases) > 0 {
		id := s.Leases[0].ID
		m.SelectedProvider = types.StringValue(id.Provider)
		m.Gseq = types.Int64Value(int64(id.Gseq))
		m.Oseq = types.Int64Value(int64(id.Oseq))
		m.LeaseID = types.StringValue(fmt.Sprintf("%s/%d/%d/%s", dseq, id.Gseq, id.Oseq, id.Provider))
		m.Price = types.StringValue(s.Leases[0].Price.Amount + s.Leases[0].Price.Denom)
	}

	ready := EvaluateReadiness(s)
	m.ReadyReplicas = types.Int64Value(int64(ready.ReadyReplicas))
	m.Endpoint = types.StringNull()
	if len(ready.Endpoints) > 0 {
		m.Endpoint = types.StringValue(ready.Endpoints[0])
	}
	// Copied so a service-less deployment yields an empty list rather than a
	// null one: "no endpoints" is a fact here, not an absence of information.
	endpoints, diags := types.ListValueFrom(ctx, types.StringType, append([]string{}, ready.Endpoints...))
	m.Endpoints = endpoints
	return diags
}

// duration parses one of the resource's Go-duration attributes.
func duration(attribute string, v types.String, diags *diag.Diagnostics) time.Duration {
	d, err := time.ParseDuration(v.ValueString())
	if err != nil || d <= 0 {
		diags.AddAttributeError(path.Root(attribute), "Invalid duration",
			attribute+" must be a positive Go duration such as \"30s\", got "+v.String())
	}
	return d
}

// poll runs fn now and then every interval until it reports done or ctx
// expires. On expiry the last failure fn reported is returned in preference to
// the bare deadline error, because that failure is what the user must act on.
func poll(ctx context.Context, interval time.Duration, fn func(context.Context) (bool, error)) error {
	var last error
	for {
		done, err := fn(ctx)
		if done {
			return nil
		}
		// Only failures raised while the context was still live are kept: the
		// final round fails with the deadline itself, which would otherwise
		// bury the reason the loop never settled.
		if err != nil && ctx.Err() == nil {
			last = err
		}
		select {
		case <-ctx.Done():
			if last != nil {
				return last
			}
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

func (r *deploymentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan deploymentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	bidTimeout := duration("bid_timeout", plan.BidTimeout, &resp.Diagnostics)
	interval := duration("poll_interval", plan.PollInterval, &resp.Diagnostics)
	timeout, diags := plan.Timeouts.Create(ctx, defaultCreateTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	created, err := r.client.CreateDeployment(ctx, plan.SDL.ValueString(), plan.Deposit.ValueFloat64())
	if err != nil {
		// Nothing exists yet, so there is nothing to clean up or record.
		resp.Diagnostics.AddError("Deployment not created", err.Error())
		return
	}

	status, err := r.lease(ctx, plan, created, bidTimeout, interval)
	if err != nil {
		r.abandon(ctx, created.Dseq, err, plan, resp)
		return
	}

	resp.Diagnostics.Append(plan.refresh(ctx, created.Dseq, status)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// lease takes a freshly created deployment through bidding to a running lease.
// Every error it returns describes a deployment that already exists and is
// billing, so its caller must clean up.
func (r *deploymentResource) lease(ctx context.Context, plan deploymentModel, created *akash.CreateDeploymentResponse, bidTimeout, interval time.Duration) (*akash.DeploymentStatus, error) {
	bidCtx, cancel := context.WithTimeout(ctx, bidTimeout)
	defer cancel()

	var winner akash.Bid
	// ponytail: a permanently unmatchable configuration — a max_bid_price in
	// the wrong denom — is only reported once bid_timeout expires, because
	// SelectBid's fatal errors are not distinguishable here from "no bid yet".
	// Upgrade path: a sentinel error from SelectBid that aborts the poll.
	err := poll(bidCtx, interval, func(ctx context.Context) (bool, error) {
		bids, err := r.client.ListBids(ctx, created.Dseq)
		if err != nil {
			return false, err
		}
		winner, err = SelectBid(created.Dseq, bids, plan.ProviderAddress.ValueString(), plan.MaxBidPrice.ValueString())
		return err == nil, err
	})
	if err != nil {
		return nil, err
	}

	// The manifest goes back verbatim and is never persisted anywhere.
	status, err := r.client.CreateLease(ctx, created.Manifest, winner.ID)
	if err != nil {
		return nil, err
	}
	if !plan.WaitForReady.ValueBool() {
		return status, nil
	}
	return r.waitReady(ctx, created.Dseq, interval)
}

// waitReady polls until every reported service reaches its replica count.
func (r *deploymentResource) waitReady(ctx context.Context, dseq string, interval time.Duration) (*akash.DeploymentStatus, error) {
	var status *akash.DeploymentStatus
	err := poll(ctx, interval, func(ctx context.Context) (bool, error) {
		s, err := r.client.GetDeployment(ctx, dseq)
		if err != nil {
			return false, err
		}
		status = s
		ready := EvaluateReadiness(s)
		switch {
		case ready.Ready:
			return true, nil
		case len(ready.Short) == 0:
			return false, fmt.Errorf("deployment %s: no service has reported status yet", dseq)
		default:
			return false, fmt.Errorf("deployment %s: services below their replica count: %s", dseq, strings.Join(ready.Short, ", "))
		}
	})
	if err != nil {
		return nil, err
	}
	return status, nil
}

// abandon handles a failure that happens once the deployment already exists and
// is billing. A successful close means nothing is left to manage, so no state
// is written. A failed close means the only thing that can ever close it is a
// later destroy, which needs the resource in state — so state is written
// *before* the error. Getting that order wrong leaks a live paid deployment.
func (r *deploymentResource) abandon(ctx context.Context, dseq string, cause error, plan deploymentModel, resp *resource.CreateResponse) {
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()

	if closeErr := r.client.DeleteDeployment(closeCtx, dseq); closeErr != nil {
		resp.Diagnostics.Append(plan.refresh(ctx, dseq, &akash.DeploymentStatus{})...)
		// Nothing was ever observed about the deployment beyond its existence.
		plan.Status = types.StringNull()
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		resp.Diagnostics.AddError("Deployment is live but incomplete, and could not be closed",
			fmt.Sprintf("Deployment %s exists and is billing.\n\nFailure: %s\n\nClosing it also failed: %s\n\n"+
				"It has been recorded in state so that `terraform destroy` can retry the close.", dseq, cause, closeErr))
		return
	}

	resp.Diagnostics.AddError("Deployment was created, then closed after a failure",
		fmt.Sprintf("Deployment %s failed after creation and has been closed, so it is no longer billing. "+
			"Nothing was written to state.\n\nFailure: %s", dseq, cause))
}

func (r *deploymentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state deploymentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	dseq := state.Dseq.ValueString()
	// The transport already retries 429/5xx/timeouts and refuses to retry
	// 401/403/malformed, so every error reaching here is one to surface now.
	status, err := r.client.GetDeployment(ctx, dseq)
	if err != nil {
		var apiErr *akash.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Deployment could not be read", fmt.Sprintf("Deployment %s: %s", dseq, err))
		return
	}

	// A closed deployment answers 200 forever and never 404s, so it is the only
	// signal that the resource is gone.
	if status.Deployment.State == stateClosed {
		resp.State.RemoveResource(ctx)
		return
	}

	resp.Diagnostics.Append(state.refresh(ctx, dseq, status)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// ImportState adopts an existing deployment by dseq, for both `terraform
// import` and an `import {}` block.
func (r *deploymentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	dseq := req.ID

	status, err := r.client.GetDeployment(ctx, dseq)
	if err != nil {
		resp.Diagnostics.AddError("Deployment could not be imported", fmt.Sprintf("Deployment %s: %s", dseq, err))
		return
	}

	// A zero timeouts.Value carries no object type at all, which the framework
	// rejects; an import has no timeouts configured, so it is explicitly null.
	// The polling knobs are client-side only and the API knows nothing about
	// them, so they take their defaults. Leaving them null breaks a destroy that
	// follows an import directly: Delete reads poll_interval from state.
	m := deploymentModel{
		WaitForReady: types.BoolValue(true),
		BidTimeout:   types.StringValue(defaultBidTimeout),
		PollInterval: types.StringValue(defaultPollInterval),
		Timeouts:     timeouts.Value{Object: types.ObjectNull(timeoutAttrTypes)},
	}
	resp.Diagnostics.Append(m.refresh(ctx, dseq, status)...)

	// deposit is derived here and only here. The ordinary Read must never
	// refresh it: combined with the RequiresReplaceIf below, a Console top-up
	// would present a known-and-differing prior and replace a live deployment.
	deposit, err := status.Deposit()
	if err != nil {
		resp.Diagnostics.AddError("Deployment escrow could not be read", fmt.Sprintf("Deployment %s: %s", dseq, err))
		return
	}
	m.Deposit = types.Float64Value(deposit)

	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func (r *deploymentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state deploymentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	interval := duration("poll_interval", plan.PollInterval, &resp.Diagnostics)
	timeout, diags := plan.Timeouts.Update(ctx, defaultUpdateTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dseq := state.Dseq.ValueString()
	// The PUT is always attempted. A resource change is refused atomically and
	// leaves the deployment untouched, so there is nothing to gain from parsing
	// the SDL to predict which changes are safe — and the API's own refusal
	// names the offending group and service better than we could.
	status, err := r.client.UpdateDeployment(ctx, dseq, plan.SDL.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Deployment update refused",
			fmt.Sprintf("Deployment %s was left running unchanged; the update was rejected before anything was applied.\n\n%s\n\n"+
				"Changes to CPU, memory or storage cannot be applied in place. To move to the new SDL, replace the deployment:\n"+
				"  terraform taint akash_deployment.<name>\n"+
				"Replacing closes the current lease and creates a new one, which means new endpoints and a new deposit.", dseq, err))
		// Prior state is kept verbatim: the deployment still runs the old SDL,
		// so recording the planned SDL would hide the pending change forever.
		resp.State.Raw = req.State.Raw
		return
	}

	if plan.WaitForReady.ValueBool() {
		ready, waitErr := r.waitReady(ctx, dseq, interval)
		if waitErr != nil {
			// The SDL was accepted, so it is applied and billing whether or not
			// it ever came up. State records that before the error, exactly as
			// a failed create does — and it must be fully known, because the
			// planned computed values are still unknown at this point.
			resp.Diagnostics.Append(plan.refresh(ctx, dseq, status)...)
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
			resp.Diagnostics.AddError("Deployment updated but never became ready",
				fmt.Sprintf("The new SDL was accepted for deployment %s, so it is applied and billing.\n\n%s", dseq, waitErr))
			return
		}
		status = ready
	}

	resp.Diagnostics.Append(plan.refresh(ctx, dseq, status)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *deploymentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state deploymentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	interval := duration("poll_interval", state.PollInterval, &resp.Diagnostics)
	timeout, diags := state.Timeouts.Delete(ctx, defaultDeleteTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dseq := state.Dseq.ValueString()
	// The client already treats a 404 and a 400 "Deployment closed" as success,
	// so destroy is safe to re-run.
	if err := r.client.DeleteDeployment(ctx, dseq); err != nil {
		resp.Diagnostics.AddError("Deployment could not be closed",
			fmt.Sprintf("Deployment %s may still be billing.\n\n%s", dseq, err))
		return
	}

	// The DELETE is accepted before the chain settles, so the close is
	// confirmed rather than assumed — returning early would drop the resource
	// from state while it is still billing.
	err := poll(ctx, interval, func(ctx context.Context) (bool, error) {
		status, err := r.client.GetDeployment(ctx, dseq)
		if err != nil {
			var apiErr *akash.APIError
			if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
				return true, nil
			}
			return false, err
		}
		if status.Deployment.State == stateClosed {
			return true, nil
		}
		return false, fmt.Errorf("deployment %s is still %s", dseq, status.Deployment.State)
	})
	if err != nil {
		resp.Diagnostics.AddError("Deployment close was not confirmed",
			fmt.Sprintf("The close of deployment %s was accepted but it has not reported as closed. "+
				"Check it in the Akash Console before assuming it stopped billing.\n\n%s", dseq, err))
	}
}
