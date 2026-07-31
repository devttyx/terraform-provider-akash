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
	stable := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}

	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages an Akash deployment by submitting SDL, selecting a bid, creating a lease, and keeping that lease open with an escrow deposit.\n\n" +
			"Deployments cost real money from Console credits while the lease is open. A `closed` deployment is removed from state on the next refresh, whether Terraform or the network closed it.\n\n" +
			"Changes made out-of-band to SDL are invisible because the Console API does not return SDL. Terraform can only compare the configured `sdl` with the value it last stored in state.\n\n" +
			"Import adopts a deployment by `dseq` and populates computed fields. Terraform cannot recover the `sdl` from the API, so add the SDL to configuration before importing.\n\n" +
			"Changing `deposit` replaces the deployment. The Console API accepts the deposit only when creating a deployment; top-ups made outside Terraform do not produce a Terraform plan.",
		Attributes: map[string]schema.Attribute{
			"sdl": schema.StringAttribute{
				MarkdownDescription: "The deployment SDL as YAML. Validated only for being non-empty and parseable; the Console API performs deployment validation. Stored in state, so any secret in its environment variables is stored too.",
				Required:            true,
				Sensitive:           true,
				Validators:          []validator.String{sdlValidator{}},
			},
			"deposit": schema.StringAttribute{
				MarkdownDescription: "Escrow deposit in ACT (USD-pegged Console credits) as a decimal string; `\"5\"` becomes `5000000 uact` on chain. A string keeps the amount exact — floats cannot represent values like `0.1`. Changing this value replaces the deployment because the Console API accepts a deposit only at creation time.",
				Required:            true,
				Validators:          []validator.String{depositValidator{}},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplaceIf(
					func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
						resp.RequiresReplace = !req.StateValue.IsNull()
					},
					"a changed deposit replaces the deployment",
					"A changed `deposit` replaces the deployment: the Console API accepts a deposit only when the deployment is created.",
				)},
			},

			"provider_address": schema.StringAttribute{
				MarkdownDescription: "Lease only from this provider. Without it the cheapest bid wins, which can pick a different provider each time the deployment is replaced; see `audited_only` for limiting that to audited providers.",
				Optional:            true,
			},
			"audited_only": schema.BoolAttribute{
				MarkdownDescription: "Only accept bids from audited providers. Off by default: any provider that undercuts on price wins the workload — and sees any secrets in the SDL's environment. Applies when a bid is selected, so at create or replace time only.",
				Optional:            true,
			},
			"max_bid_price": schema.StringAttribute{
				MarkdownDescription: "Reject bids above this price, as an amount and a denom, e.g. `\"1.5uact\"`. Compared literally against the bid's own denom. A mismatched denom is an error, never a conversion. Bids settle in `uact`, even though SDL prices are quoted in `uakt`.",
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
			"status": schema.StringAttribute{
				MarkdownDescription: "Deployment state as the API reports it, `active` or `closed`. A closed deployment is removed from state on the next refresh.",
				Computed:            true,
			},
			"ready_replicas": schema.Int64Attribute{
				MarkdownDescription: "Total ready replicas across every reported service.",
				Computed:            true,
			},
			"endpoint": schema.StringAttribute{
				MarkdownDescription: "First endpoint, or null when no service is exposed. This is a bare hostname with no scheme; write `\"https://${akash_deployment.x.endpoint}\"`.",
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

type deploymentModel struct {
	SDL             types.String `tfsdk:"sdl"`
	Deposit         types.String `tfsdk:"deposit"`
	ProviderAddress types.String `tfsdk:"provider_address"`
	AuditedOnly     types.Bool   `tfsdk:"audited_only"`
	MaxBidPrice     types.String `tfsdk:"max_bid_price"`
	WaitForReady    types.Bool   `tfsdk:"wait_for_ready"`
	BidTimeout      types.String `tfsdk:"bid_timeout"`
	PollInterval    types.String `tfsdk:"poll_interval"`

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

const (
	defaultCreateTimeout = 30 * time.Minute
	defaultUpdateTimeout = 30 * time.Minute
	defaultDeleteTimeout = 15 * time.Minute
	closeTimeout         = 2 * time.Minute
)

var timeoutAttrTypes = map[string]attr.Type{
	"create": types.StringType,
	"update": types.StringType,
	"delete": types.StringType,
}

const (
	defaultBidTimeout   = "5m"
	defaultPollInterval = "10s"
)

const stateClosed = "closed"

func (m *deploymentModel) refresh(ctx context.Context, dseq string, s *akash.DeploymentStatus) diag.Diagnostics {
	m.ID = types.StringValue(dseq)
	m.Dseq = types.StringValue(dseq)
	m.Status = types.StringValue(s.Deployment.State)

	m.SelectedProvider, m.LeaseID, m.Price = types.StringNull(), types.StringNull(), types.StringNull()
	m.Gseq, m.Oseq = types.Int64Null(), types.Int64Null()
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
	endpoints, diags := types.ListValueFrom(ctx, types.StringType, append([]string{}, ready.Endpoints...))
	m.Endpoints = endpoints
	return diags
}

func duration(attribute string, v types.String, diags *diag.Diagnostics) time.Duration {
	d, err := time.ParseDuration(v.ValueString())
	if err != nil || d <= 0 {
		diags.AddAttributeError(path.Root(attribute), "Invalid duration",
			attribute+" must be a positive Go duration such as \"30s\", got "+v.String())
	}
	return d
}

func poll(ctx context.Context, interval time.Duration, fn func(context.Context) (bool, error)) error {
	var last error
	for {
		done, err := fn(ctx)
		if done {
			return nil
		}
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

	created, err := r.client.CreateDeployment(ctx, plan.SDL.ValueString(), plan.Deposit.ValueString())
	if err != nil {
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

func (r *deploymentResource) lease(ctx context.Context, plan deploymentModel, created *akash.CreateDeploymentResponse, bidTimeout, interval time.Duration) (*akash.DeploymentStatus, error) {
	bidCtx, cancel := context.WithTimeout(ctx, bidTimeout)
	defer cancel()

	var audited map[string]bool
	if plan.AuditedOnly.ValueBool() {
		providers, err := r.client.ListProviders(bidCtx)
		if err != nil {
			return nil, fmt.Errorf("listing providers to enforce audited_only: %w", err)
		}
		audited = make(map[string]bool, len(providers))
		for _, p := range providers {
			if p.IsAudited {
				audited[p.Owner] = true
			}
		}
	}

	var winner akash.Bid
	err := poll(bidCtx, interval, func(ctx context.Context) (bool, error) {
		bids, err := r.client.ListBids(ctx, created.Dseq)
		if err != nil {
			return false, err
		}
		winner, err = SelectBid(created.Dseq, bids, plan.ProviderAddress.ValueString(), plan.MaxBidPrice.ValueString(), audited)
		return err == nil, err
	})
	if err != nil {
		return nil, err
	}

	status, err := r.client.CreateLease(ctx, created.Manifest, winner.ID)
	if err != nil {
		return nil, err
	}
	if !plan.WaitForReady.ValueBool() {
		return status, nil
	}
	return r.waitReady(ctx, created.Dseq, interval)
}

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

func (r *deploymentResource) abandon(ctx context.Context, dseq string, cause error, plan deploymentModel, resp *resource.CreateResponse) {
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()

	if closeErr := r.client.DeleteDeployment(closeCtx, dseq); closeErr != nil {
		resp.Diagnostics.Append(plan.refresh(ctx, dseq, &akash.DeploymentStatus{})...)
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

	if status.Deployment.State == stateClosed {
		resp.State.RemoveResource(ctx)
		return
	}

	resp.Diagnostics.Append(state.refresh(ctx, dseq, status)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *deploymentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	dseq := req.ID

	status, err := r.client.GetDeployment(ctx, dseq)
	if err != nil {
		resp.Diagnostics.AddError("Deployment could not be imported", fmt.Sprintf("Deployment %s: %s", dseq, err))
		return
	}

	m := deploymentModel{
		WaitForReady: types.BoolValue(true),
		BidTimeout:   types.StringValue(defaultBidTimeout),
		PollInterval: types.StringValue(defaultPollInterval),
		Timeouts:     timeouts.Value{Object: types.ObjectNull(timeoutAttrTypes)},
	}
	resp.Diagnostics.Append(m.refresh(ctx, dseq, status)...)

	deposit, err := status.Deposit()
	if err != nil {
		resp.Diagnostics.AddError("Deployment escrow could not be read", fmt.Sprintf("Deployment %s: %s", dseq, err))
		return
	}
	m.Deposit = types.StringValue(deposit)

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
	status, err := r.client.UpdateDeployment(ctx, dseq, plan.SDL.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Deployment update refused",
			fmt.Sprintf("Deployment %s was left running unchanged; the update was rejected before anything was applied.\n\n%s\n\n"+
				"Changes to CPU, memory or storage cannot be applied in place. To move to the new SDL, replace the deployment:\n"+
				"  terraform taint akash_deployment.<name>\n"+
				"Replacing closes the current lease and creates a new one, which means new endpoints and a new deposit.", dseq, err))
		resp.State.Raw = req.State.Raw
		return
	}

	if plan.WaitForReady.ValueBool() {
		ready, waitErr := r.waitReady(ctx, dseq, interval)
		if waitErr != nil {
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
	if err := r.client.DeleteDeployment(ctx, dseq); err != nil {
		resp.Diagnostics.AddError("Deployment could not be closed",
			fmt.Sprintf("Deployment %s may still be billing.\n\n%s", dseq, err))
		return
	}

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
