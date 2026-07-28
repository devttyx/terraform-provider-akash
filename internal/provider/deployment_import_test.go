package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// --- Task 9: Import -------------------------------------------------------

func TestImportPopulatesComputedFields(t *testing.T) {
	r, _ := newMockAPI(t, map[string]http.HandlerFunc{
		"GET /v1/deployments": json(http.StatusOK, statusBody("active", 1, 1)),
	})

	resp := &fwresource.ImportStateResponse{State: nullState(t)}
	r.ImportState(testCtx, fwresource.ImportStateRequest{ID: testDseq}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("ImportState: %v", resp.Diagnostics)
	}
	got := readModel(t, resp.State)
	for _, tc := range []struct{ name, got, want string }{
		{"id", got.ID.ValueString(), testDseq},
		{"dseq", got.Dseq.ValueString(), testDseq},
		{"selected_provider", got.SelectedProvider.ValueString(), testProvider},
		{"lease_id", got.LeaseID.ValueString(), testDseq + "/1/1/" + testProvider},
		{"price", got.Price.ValueString(), "0.383802000000000000uact"},
		{"status", got.Status.ValueString(), "active"},
		{"endpoint", got.Endpoint.ValueString(), "web.ingress.example.com"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

// TestImportDerivesDeposit covers PROBE-FINDINGS §5.5: deposit is the one
// configured value the API can return, summed from the append-only deposits[]
// record. Without it the first post-import plan compares a config value against
// a null prior — which is exactly the case RequiresReplaceIf must not fire on,
// but leaving it null also means the value never round-trips.
func TestImportDerivesDeposit(t *testing.T) {
	r, _ := newMockAPI(t, map[string]http.HandlerFunc{
		"GET /v1/deployments": json(http.StatusOK, statusBody("active", 1, 1)),
	})

	resp := &fwresource.ImportStateResponse{State: nullState(t)}
	r.ImportState(testCtx, fwresource.ImportStateRequest{ID: testDseq}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("ImportState: %v", resp.Diagnostics)
	}
	// The fixture escrow holds 5000000 uact, and 1 ACT = 1e6 uact.
	if got := readModel(t, resp.State).Deposit.ValueFloat64(); got != 5 {
		t.Errorf("deposit = %v, want 5 derived from escrow deposits[]", got)
	}
}

// TestImportPopulatesPollingDefaults guards the destroy path. Delete reads
// poll_interval from state, not from config, so an import that leaves it null
// makes `terraform destroy` fail on a deployment that was never applied first —
// leaving a live paid deployment with no way to close it from Terraform.
func TestImportPopulatesPollingDefaults(t *testing.T) {
	r, _ := newMockAPI(t, map[string]http.HandlerFunc{
		"GET /v1/deployments": json(http.StatusOK, statusBody("active", 1, 1)),
	})

	resp := &fwresource.ImportStateResponse{State: nullState(t)}
	r.ImportState(testCtx, fwresource.ImportStateRequest{ID: testDseq}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("ImportState: %v", resp.Diagnostics)
	}
	got := readModel(t, resp.State)
	if got.PollInterval.ValueString() != defaultPollInterval {
		t.Errorf("poll_interval = %q, want the default %q", got.PollInterval.ValueString(), defaultPollInterval)
	}
	if got.BidTimeout.ValueString() != defaultBidTimeout {
		t.Errorf("bid_timeout = %q, want the default %q", got.BidTimeout.ValueString(), defaultBidTimeout)
	}
	if !got.WaitForReady.ValueBool() {
		t.Errorf("wait_for_ready = %v, want the default true", got.WaitForReady)
	}
}

// planDeposit runs deposit's plan modifiers over a prior state and a plan, and
// reports whether they demanded a replacement.
func planDeposit(t *testing.T, prior, planned types.Float64) bool {
	t.Helper()

	attribute, ok := deploymentSchema(t).Attributes["deposit"].(schema.Float64Attribute)
	if !ok {
		t.Fatal("deposit is not a float64 attribute")
	}

	priorModel, plannedModel := storedModel(), storedModel()
	priorModel.Deposit, plannedModel.Deposit = prior, planned

	resp := &planmodifier.Float64Response{}
	for _, m := range attribute.PlanModifiers {
		m.PlanModifyFloat64(testCtx, planmodifier.Float64Request{
			State:       stateOf(t, priorModel),
			Plan:        planOf(t, plannedModel),
			StateValue:  prior,
			PlanValue:   planned,
			ConfigValue: planned,
		}, resp)
	}
	if resp.Diagnostics.HasError() {
		t.Fatalf("plan modifiers: %v", resp.Diagnostics)
	}
	return resp.RequiresReplace
}

// TestDepositRequiresReplaceOnlyWhenPriorIsKnown covers the 2026-07-26 decision
// and its safety guard together. There is no top-up endpoint, so an edited
// deposit can only be honoured by replacing the deployment — but a null prior
// (an import that could not derive one) must be adopted from config silently,
// or the first post-import apply destroys a live paid deployment.
func TestDepositRequiresReplaceOnlyWhenPriorIsKnown(t *testing.T) {
	for _, tc := range []struct {
		name          string
		prior, planed types.Float64
		want          bool
	}{
		{"prior known and differs", types.Float64Value(5), types.Float64Value(10), true},
		{"prior known and equal", types.Float64Value(5), types.Float64Value(5), false},
		{"prior null", types.Float64Null(), types.Float64Value(5), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := planDeposit(t, tc.prior, tc.planed); got != tc.want {
				t.Errorf("requires replace = %v, want %v", got, tc.want)
			}
		})
	}
}

// statusWithEscrow renders a deployment whose escrow holds a given uact total,
// so a Console top-up can be simulated between two plans.
func statusWithEscrow(uact string) string {
	return strings.Replace(statusBody("active", 1, 1), "5000000.000000000000000000", uact, 1)
}

// importConfig points the provider at a mock API and declares the deployment
// exactly as a user would after adopting it.
func importConfig(endpoint string) string {
	return `
provider "akash" {
  endpoint = ` + strconv.Quote(endpoint) + `
}

resource "akash_deployment" "test" {
  sdl     = ` + strconv.Quote(testSDL) + `
  deposit = 5
}
`
}

// TestImportThenPlanDoesNotReplace is the single most important test in the
// suite: getting it wrong destroys a live paid deployment on the first apply
// after an import. It drives a real `terraform import` followed by a real plan
// and asserts the planned action is an in-place update, never a replacement.
//
// The second plan simulates a Console top-up doubling the escrow. deposit is
// derived on the import path only and never refreshed, so the observed change
// must not reach state and must not present RequiresReplaceIf with a
// known-and-differing prior.
func TestImportThenPlanDoesNotReplace(t *testing.T) {
	t.Setenv("AKASH_CONSOLE_API_KEY", "import-test-never-used")

	escrow := "5000000.000000000000000000"
	var closed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case !strings.HasPrefix(r.URL.Path, "/v1/deployments/"):
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotImplemented)
		case r.Method == http.MethodDelete:
			// The test framework destroys what it imported once the steps end.
			closed.Store(true)
			w.Write([]byte(`{"data":{"success":true}}`))
		case closed.Load():
			w.Write([]byte(statusBody("closed", 0, 1)))
		default:
			w.Write([]byte(statusWithEscrow(escrow)))
		}
	}))
	t.Cleanup(srv.Close)

	expectAction := func(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
		return resource.ConfigPlanChecks{
			PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("akash_deployment.test", action),
			},
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){
			"akash": providerserver.NewProtocol6WithError(New("test")()),
		},
		Steps: []resource.TestStep{
			{
				Config:             importConfig(srv.URL),
				ResourceName:       "akash_deployment.test",
				ImportState:        true,
				ImportStateId:      testDseq,
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported %d instances, want 1", len(states))
					}
					if got := states[0].Attributes["deposit"]; got != "5" {
						return fmt.Errorf("imported deposit = %q, want 5 derived from escrow", got)
					}
					return nil
				},
			},
			{
				// sdl is unrecoverable from the API, so the first apply after an
				// import always carries it in — as an in-place update, never a
				// replacement.
				Config:           importConfig(srv.URL),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
			},
			{
				// A Console top-up doubles the escrow. deposit is derived on the
				// import path only, so the refresh must not observe it and the
				// plan must stay a no-op.
				PreConfig:        func() { escrow = "10000000.000000000000000000" },
				Config:           importConfig(srv.URL),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionNoop),
			},
		},
	})
}
