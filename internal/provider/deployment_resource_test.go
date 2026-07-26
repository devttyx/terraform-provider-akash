package provider

import (
	"context"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func deploymentSchema(t *testing.T) schema.Schema {
	t.Helper()
	ctx := context.Background()

	resp := &fwresource.SchemaResponse{}
	newDeploymentResource().Schema(ctx, fwresource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	if diags := resp.Schema.ValidateImplementation(ctx); diags.HasError() {
		t.Fatalf("schema implementation: %v", diags)
	}
	return resp.Schema
}

func TestDeploymentResourceSchemaShape(t *testing.T) {
	s := deploymentSchema(t)

	var required, optional, computed []string
	for name, attr := range s.Attributes {
		switch {
		case attr.IsRequired():
			required = append(required, name)
		case attr.IsOptional():
			optional = append(optional, name)
		default:
			computed = append(computed, name)
		}
	}
	slices.Sort(required)
	slices.Sort(optional)
	slices.Sort(computed)

	// GRILL-ME §3: no bid_strategy (one fixed algorithm), no manifest (held in
	// memory during Create only), no created_at (a block height, not a time).
	assertNames(t, "required", required, []string{"deposit", "sdl"})
	assertNames(t, "optional", optional, []string{"bid_timeout", "max_bid_price", "poll_interval", "provider_address", "wait_for_ready"})
	assertNames(t, "computed", computed, []string{
		"dseq", "endpoint", "endpoints", "gseq", "id", "lease_id", "oseq", "price", "ready_replicas", "selected_provider", "status",
	})

	if _, ok := s.Blocks["timeouts"]; !ok {
		t.Error("no timeouts block")
	}
	for _, gone := range []string{"bid_strategy", "manifest", "created_at", "updated_at"} {
		if _, ok := s.Attributes[gone]; ok {
			t.Errorf("%q was dropped by GRILL-ME §3 but is still in the schema", gone)
		}
	}
	if !s.Attributes["sdl"].IsSensitive() {
		t.Error("sdl is not sensitive: it carries service env vars into state")
	}
}

func TestDeploymentResourceStableComputedFieldsUseState(t *testing.T) {
	s := deploymentSchema(t)
	useState := reflect.TypeOf(stringplanmodifier.UseStateForUnknown())

	carries := func(name string) bool {
		attr, ok := s.Attributes[name].(schema.StringAttribute)
		if !ok {
			t.Fatalf("%q is not a string attribute", name)
		}
		return slices.ContainsFunc(attr.PlanModifiers, func(m planmodifier.String) bool {
			return reflect.TypeOf(m) == useState
		})
	}

	// Identity and price cannot move without the lease being replaced, so
	// carrying them from state keeps them off every plan as "known after apply".
	for _, name := range []string{"id", "dseq", "selected_provider", "lease_id", "price"} {
		if !carries(name) {
			t.Errorf("%q should use state for unknown", name)
		}
	}
	// Status and endpoints change while the deployment runs; carrying them
	// would hide a real change behind a stale value.
	for _, name := range []string{"status", "endpoint"} {
		if carries(name) {
			t.Errorf("%q must not use state for unknown: it changes at runtime", name)
		}
	}
}

// deploymentConfig is a minimal configuration whose only variable is the SDL.
func deploymentConfig(sdl string) string {
	return `
provider "akash" {}

resource "akash_deployment" "test" {
  sdl     = ` + strconv.Quote(sdl) + `
  deposit = 5
}
`
}

// TestDeploymentSDLValidationPlanOnly drives the SDL validator through a real
// terraform plan, which is the only way to prove it is actually wired into the
// resource's schema rather than merely correct in isolation.
func TestDeploymentSDLValidationPlanOnly(t *testing.T) {
	t.Setenv("AKASH_CONSOLE_API_KEY", "plan-only-never-used")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){
			"akash": providerserver.NewProtocol6WithError(New("test")()),
		},
		Steps: []resource.TestStep{
			{
				Config:             deploymentConfig("version: \"2.0\"\nservices:\n  web:\n    image: nginx\n"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config:      deploymentConfig("version: \"2.0\"\n\tservices: [oops"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid SDL`),
			},
			{
				Config:      deploymentConfig("   "),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Empty SDL`),
			},
		},
	})
}

func assertNames(t *testing.T, kind string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s attributes = %v, want %v", kind, got, want)
	}
}
