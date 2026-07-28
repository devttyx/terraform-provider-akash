package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/devttyx/terraform-provider-akash/internal/akash"
)

// paidTestsEnvVar is the second switch on the acceptance suite. TF_ACC is set
// by every provider acceptance run in existence, so it cannot be the only thing
// standing between `go test ./...` and a real charge.
const paidTestsEnvVar = "AKASH_ACC_RUN_PAID_TESTS"

// errPaidTestsDisabled means the caller never asked to spend money. It is a
// skip, not a failure — unlike every other reason the suite cannot run.
var errPaidTestsDisabled = errors.New("paid acceptance tests are not enabled")

func paidAcceptanceReady() error {
	if os.Getenv("TF_ACC") == "" || os.Getenv(paidTestsEnvVar) != "1" {
		return errPaidTestsDisabled
	}
	if os.Getenv(apiKeyEnvVar) == "" {
		return fmt.Errorf("%s must be set: the paid acceptance suite talks to the real Console API", apiKeyEnvVar)
	}
	return nil
}

func requirePaidAcceptance(t *testing.T) {
	t.Helper()
	err := paidAcceptanceReady()
	switch {
	case errors.Is(err, errPaidTestsDisabled):
		t.Skipf("skipping: set TF_ACC=1 and %s=1 to run the paid acceptance suite, which spends real Console credits", paidTestsEnvVar)
	case err != nil:
		t.Fatal(err)
	}
}

// accDeposit is deliberately the smallest deposit the probe proved works. It is
// refunded when the lease closes; the run's real cost is the few uact of lease
// settlement in between.
const accDeposit = 5

// accConfig deploys a tiny public image with no persistent storage, so the
// lease is as cheap and as fast to schedule as the network allows.
const accConfig = `
provider "akash" {}

resource "akash_deployment" "acc" {
  deposit     = 5
  bid_timeout = "10m"

  sdl = <<-EOT
    version: "2.0"

    services:
      web:
        image: nginxinc/nginx-unprivileged:1.27-alpine
        expose:
          - port: 8080
            as: 80
            to:
              - global: true

    profiles:
      compute:
        web:
          resources:
            cpu:
              units: 0.1
            memory:
              size: 128Mi
            storage:
              size: 128Mi
      placement:
        dcloud:
          pricing:
            web:
              denom: uakt
              amount: 10000

    deployment:
      web:
        dcloud:
          profile: web
          count: 1
  EOT
}
`

// TestAccDeploymentLifecycle is the gated end-to-end run: create, lease, read
// back, then destroy, against the real Console API. It is the only test in this
// repository that costs money, and it never runs without both switches.
func TestAccDeploymentLifecycle(t *testing.T) {
	requirePaidAcceptance(t)

	// dseq is captured as soon as the deployment exists so the sweeper has
	// something to close even when a later step blows up.
	var dseq string
	t.Cleanup(func() { sweep(t, &dseq) })

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){
			"akash": providerserver.NewProtocol6WithError(New("acc")()),
		},
		Steps: []resource.TestStep{
			{
				Config: accConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					capture("akash_deployment.acc", "dseq", &dseq),
					resource.TestCheckResourceAttr("akash_deployment.acc", "status", "active"),
					resource.TestCheckResourceAttr("akash_deployment.acc", "deposit", fmt.Sprint(accDeposit)),
					resource.TestCheckResourceAttrSet("akash_deployment.acc", "selected_provider"),
					resource.TestCheckResourceAttrSet("akash_deployment.acc", "endpoint"),
				),
			},
			{
				ResourceName:      "akash_deployment.acc",
				ImportState:       true,
				ImportStateVerify: false, // sdl is unrecoverable from the API by design
			},
		},
	})
}

// capture records an attribute into out so the sweeper and the failure report
// can name the deployment.
func capture(name, attribute string, out *string) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		rs, ok := state.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("%s is not in state", name)
		}
		*out = rs.Primary.Attributes[attribute]
		return nil
	}
}

// sweep closes anything the run created. Terraform's own destroy already tries,
// so this is the second attempt for the case that matters: a run that died
// before destroy, leaving a deployment billing. DeleteDeployment is idempotent,
// so closing an already-closed deployment is a no-op.
func sweep(t *testing.T, dseq *string) {
	if *dseq == "" {
		return
	}
	if t.Failed() {
		// Printed unconditionally on failure: if the sweep also fails, this is
		// the only place the user learns what to close by hand.
		t.Logf("acceptance run failed with deployment %s — verify it is closed at https://console.akash.network", *dseq)
	}

	client := akash.New(defaultEndpoint, os.Getenv(apiKeyEnvVar), "terraform-provider-akash/acc", defaultHTTPTimeout)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := client.DeleteDeployment(ctx, *dseq); err != nil {
		t.Errorf("sweeper could not close deployment %s, it may still be billing: %v", *dseq, err)
	}
}
