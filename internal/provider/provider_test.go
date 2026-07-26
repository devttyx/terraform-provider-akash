package provider

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/devttyx/terraform-provider-akash/internal/akash"
)

// configure runs the provider's Configure with the given attributes set and
// every other attribute null, and returns the client it produced.
func configure(t *testing.T, attrs map[string]tftypes.Value) (*akash.Client, diag.Diagnostics) {
	t.Helper()
	ctx := context.Background()

	p := New("test")()
	schemaResp := &fwprovider.SchemaResponse{}
	p.Schema(ctx, fwprovider.SchemaRequest{}, schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("provider schema: %v", schemaResp.Diagnostics)
	}

	objType, ok := schemaResp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	if !ok {
		t.Fatal("provider schema is not an object")
	}
	values := make(map[string]tftypes.Value, len(objType.AttributeTypes))
	for name, attrType := range objType.AttributeTypes {
		if v, set := attrs[name]; set {
			values[name] = v
		} else {
			values[name] = tftypes.NewValue(attrType, nil)
		}
	}

	resp := &fwprovider.ConfigureResponse{}
	p.Configure(ctx, fwprovider.ConfigureRequest{Config: tfsdk.Config{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(objType, values),
	}}, resp)

	client, _ := resp.ResourceData.(*akash.Client)
	return client, resp.Diagnostics
}

func TestConfigureAPIKeyFromEnv(t *testing.T) {
	t.Setenv("AKASH_CONSOLE_API_KEY", "env-key")

	client, diags := configure(t, nil)
	if diags.HasError() {
		t.Fatalf("Configure: %v", diags)
	}
	if client.APIKey != "env-key" {
		t.Errorf("APIKey = %q, want env-key", client.APIKey)
	}

	// An explicit config value wins over the environment.
	client, diags = configure(t, map[string]tftypes.Value{
		"api_key": tftypes.NewValue(tftypes.String, "config-key"),
	})
	if diags.HasError() {
		t.Fatalf("Configure: %v", diags)
	}
	if client.APIKey != "config-key" {
		t.Errorf("APIKey = %q, want config-key", client.APIKey)
	}
}

func TestConfigureHTTPTimeout(t *testing.T) {
	t.Setenv("AKASH_CONSOLE_API_KEY", "env-key")

	client, diags := configure(t, map[string]tftypes.Value{
		"http_timeout": tftypes.NewValue(tftypes.String, "5s"),
	})
	if diags.HasError() {
		t.Fatalf("Configure: %v", diags)
	}
	if client.HTTPClient.Timeout != 5*time.Second {
		t.Errorf("timeout = %v, want 5s", client.HTTPClient.Timeout)
	}

	for _, bad := range []string{"soon", "0s", "-1s"} {
		if _, diags := configure(t, map[string]tftypes.Value{
			"http_timeout": tftypes.NewValue(tftypes.String, bad),
		}); !diags.HasError() {
			t.Errorf("http_timeout %q: want an error diagnostic, got none", bad)
		}
	}
}

func TestConfigureMissingAPIKeyDiagnostic(t *testing.T) {
	t.Setenv("AKASH_CONSOLE_API_KEY", "")

	client, diags := configure(t, nil)
	if !diags.HasError() {
		t.Fatal("want an error diagnostic, got none")
	}
	if client != nil {
		t.Error("a client was configured despite the missing key")
	}
	if !strings.Contains(diags.Errors()[0].Detail(), "AKASH_CONSOLE_API_KEY") {
		t.Errorf("diagnostic does not name the env var: %v", diags)
	}
}
