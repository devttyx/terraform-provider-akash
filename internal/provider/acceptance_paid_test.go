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

const paidTestsEnvVar = "AKASH_ACC_RUN_PAID_TESTS"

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

const accDeposit = "5"

const accConfig = `
provider "akash" {}

resource "akash_deployment" "acc" {
  deposit     = "5"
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

func TestAccDeploymentLifecycle(t *testing.T) {
	requirePaidAcceptance(t)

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
				ImportStateVerify: false,
			},
		},
	})
}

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

func sweep(t *testing.T, dseq *string) {
	if *dseq == "" {
		return
	}
	if t.Failed() {
		t.Logf("acceptance run failed with deployment %s — verify it is closed at https://console.akash.network", *dseq)
	}

	client := akash.New(defaultEndpoint, os.Getenv(apiKeyEnvVar), "terraform-provider-akash/acc", defaultHTTPTimeout)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := client.DeleteDeployment(ctx, *dseq); err != nil {
		t.Errorf("sweeper could not close deployment %s, it may still be billing: %v", *dseq, err)
	}
}
