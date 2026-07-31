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

func TestImportDerivesDeposit(t *testing.T) {
	r, _ := newMockAPI(t, map[string]http.HandlerFunc{
		"GET /v1/deployments": json(http.StatusOK, statusBody("active", 1, 1)),
	})

	resp := &fwresource.ImportStateResponse{State: nullState(t)}
	r.ImportState(testCtx, fwresource.ImportStateRequest{ID: testDseq}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("ImportState: %v", resp.Diagnostics)
	}
	if got := readModel(t, resp.State).Deposit.ValueString(); got != "5" {
		t.Errorf("deposit = %v, want \"5\" derived from escrow deposits[]", got)
	}
}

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

func planDeposit(t *testing.T, prior, planned types.String) bool {
	t.Helper()

	attribute, ok := deploymentSchema(t).Attributes["deposit"].(schema.StringAttribute)
	if !ok {
		t.Fatal("deposit is not a string attribute")
	}

	priorModel, plannedModel := storedModel(), storedModel()
	priorModel.Deposit, plannedModel.Deposit = prior, planned

	resp := &planmodifier.StringResponse{}
	for _, m := range attribute.PlanModifiers {
		m.PlanModifyString(testCtx, planmodifier.StringRequest{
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

func TestDepositRequiresReplaceOnlyWhenPriorIsKnown(t *testing.T) {
	for _, tc := range []struct {
		name          string
		prior, planed types.String
		want          bool
	}{
		{"prior known and differs", types.StringValue("5"), types.StringValue("10"), true},
		{"prior known and equal", types.StringValue("5"), types.StringValue("5"), false},
		{"prior null", types.StringNull(), types.StringValue("5"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := planDeposit(t, tc.prior, tc.planed); got != tc.want {
				t.Errorf("requires replace = %v, want %v", got, tc.want)
			}
		})
	}
}

func statusWithEscrow(uact string) string {
	return strings.Replace(statusBody("active", 1, 1), "5000000.000000000000000000", uact, 1)
}

func importConfig(endpoint string) string {
	return `
provider "akash" {
  endpoint = ` + strconv.Quote(endpoint) + `
}

resource "akash_deployment" "test" {
  sdl     = ` + strconv.Quote(testSDL) + `
  deposit = "5"
}
`
}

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
				Config:           importConfig(srv.URL),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionUpdate),
			},
			{
				PreConfig:        func() { escrow = "10000000.000000000000000000" },
				Config:           importConfig(srv.URL),
				ConfigPlanChecks: expectAction(plancheck.ResourceActionNoop),
			},
		},
	})
}
