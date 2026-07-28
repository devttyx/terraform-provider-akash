package provider

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	fwdatasource "github.com/hashicorp/terraform-plugin-framework/datasource"
	dsschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// --- Task 10: data sources ------------------------------------------------

// dataSchema renders a data source's schema and checks the framework accepts it.
func dataSchema(t *testing.T, d fwdatasource.DataSource) dsschema.Schema {
	t.Helper()
	resp := &fwdatasource.SchemaResponse{}
	d.Schema(testCtx, fwdatasource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	if diags := resp.Schema.ValidateImplementation(testCtx); diags.HasError() {
		t.Fatalf("schema implementation: %v", diags)
	}
	return resp.Schema
}

// readData drives a data source's Read with a model as its configuration and
// returns whatever it wrote back.
func readData(t *testing.T, d fwdatasource.DataSource, config any, into any) fwdatasource.ReadResponse {
	t.Helper()
	s := dataSchema(t, d)
	empty := tftypes.NewValue(s.Type().TerraformType(testCtx), nil)

	cfg := tfsdk.State{Schema: s, Raw: empty}
	if diags := cfg.Set(testCtx, config); diags.HasError() {
		t.Fatalf("build config: %v", diags)
	}

	resp := fwdatasource.ReadResponse{State: tfsdk.State{Schema: s, Raw: empty}}
	d.Read(testCtx, fwdatasource.ReadRequest{Config: tfsdk.Config{Schema: s, Raw: cfg.Raw}}, &resp)
	if resp.Diagnostics.HasError() {
		return resp
	}
	if diags := resp.State.Get(testCtx, into); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	return resp
}

func TestDeploymentDataSourceRead(t *testing.T) {
	client, _ := mockClient(t, map[string]http.HandlerFunc{
		"GET /v1/deployments": json(http.StatusOK, statusBody("active", 1, 1)),
	})

	var got deploymentDataModel
	readData(t, &deploymentDataSource{client: client}, deploymentDataModel{
		Dseq:      types.StringValue(testDseq),
		Endpoints: types.ListNull(types.StringType),
	}, &got)

	for _, tc := range []struct{ name, got, want string }{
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
	if got.ReadyReplicas.ValueInt64() != 1 {
		t.Errorf("ready_replicas = %d, want 1", got.ReadyReplicas.ValueInt64())
	}
}

// listBody renders a page of GET /v1/deployments. Its elements carry the same
// shape as a single GET, which is what the client decodes.
func listBody(dseqs ...string) string {
	elements := make([]string, len(dseqs))
	for i, dseq := range dseqs {
		inner := strings.Replace(statusBody("active", 1, 1), testDseq, dseq, -1)
		elements[i] = strings.TrimSuffix(strings.TrimPrefix(inner, `{"data":`), `}`)
	}
	return `{"data":{"deployments":[` + strings.Join(elements, ",") +
		`],"pagination":{"total":` + itoa(len(dseqs)) + `,"skip":10,"limit":2,"hasMore":false}}}`
}

// TestDeploymentsDataSourceList proves the page is decoded element by element
// and that skip/limit are honoured server-side rather than sliced locally.
func TestDeploymentsDataSourceList(t *testing.T) {
	var query string
	client, _ := mockClient(t, map[string]http.HandlerFunc{
		"GET /v1/deployments": func(w http.ResponseWriter, r *http.Request) {
			query = r.URL.RawQuery
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(listBody("111", "222")))
		},
	})

	var got deploymentsDataModel
	readData(t, &deploymentsDataSource{client: client}, deploymentsDataModel{
		Skip:  types.Int64Value(10),
		Limit: types.Int64Value(2),
	}, &got)

	for _, want := range []string{"skip=10", "limit=2"} {
		if !strings.Contains(query, want) {
			t.Errorf("query %q does not carry %q", query, want)
		}
	}
	if len(got.Deployments) != 2 {
		t.Fatalf("decoded %d deployments, want 2", len(got.Deployments))
	}
	for i, want := range []string{"111", "222"} {
		if got.Deployments[i].Dseq.ValueString() != want {
			t.Errorf("deployments[%d].dseq = %q, want %q", i, got.Deployments[i].Dseq.ValueString(), want)
		}
	}
	if got.Deployments[0].Endpoint.ValueString() != "web.ingress.example.com" {
		t.Errorf("deployments[0].endpoint = %q, want the element's own endpoint", got.Deployments[0].Endpoint.ValueString())
	}
}

// TestProviderExposesDataSources proves the data sources are actually reachable
// from a configuration, not merely implemented.
func TestProviderExposesDataSources(t *testing.T) {
	var got []string
	for _, factory := range New("test")().(*akashProvider).DataSources(testCtx) {
		resp := &fwdatasource.MetadataResponse{}
		factory().Metadata(testCtx, fwdatasource.MetadataRequest{ProviderTypeName: "akash"}, resp)
		got = append(got, resp.TypeName)
	}

	slices.Sort(got)
	want := []string{"akash_deployment", "akash_deployments", "akash_providers"}
	if !slices.Equal(got, want) {
		t.Errorf("data sources = %v, want %v", got, want)
	}
}
