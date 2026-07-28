package provider

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

// --- Task 11: akash_providers ---------------------------------------------

// providersBody is a bare array, the one endpoint with no data envelope. It
// carries an offline provider and a region-less one so every filter has
// something to exclude.
const providersBody = `[
  {"owner":"akash1west","hostUri":"https://west.example.com","isOnline":true,"isAudited":true,"ipCountry":"US",
   "attributes":[{"key":"region","value":"us-west","auditedBy":[]},{"key":"tier","value":"community"}]},
  {"owner":"akash1east","hostUri":"https://east.example.com","isOnline":true,"ipCountry":"DE",
   "attributes":[{"key":"region","value":"us-east"}]},
  {"owner":"akash1noregion","hostUri":"https://nowhere.example.com","isOnline":true,"ipCountry":null,
   "attributes":[{"key":"tier","value":"community"}]},
  {"owner":"akash1offline","hostUri":"https://offline.example.com","isOnline":false,
   "attributes":[{"key":"region","value":"us-west"}]}
]`

// readProviders runs the data source against the canned list with the given
// filters and returns the addresses it kept, in order.
func readProviders(t *testing.T, config providersDataModel) ([]string, providersDataModel) {
	t.Helper()
	client, _ := mockClient(t, map[string]http.HandlerFunc{
		"GET /v1/providers": json(http.StatusOK, providersBody),
	})

	var got providersDataModel
	readData(t, &providersDataSource{client: client}, config, &got)

	addresses := make([]string, len(got.Providers))
	for i, p := range got.Providers {
		addresses[i] = p.Address.ValueString()
	}
	return addresses, got
}

func TestProvidersDataSourceUnfiltered(t *testing.T) {
	addresses, got := readProviders(t, providersDataModel{})

	// PROBE-FINDINGS §6: only 3% of providers are online, so the default is
	// online-only — an unfiltered providers[0] would otherwise pick a dead one.
	want := []string{"akash1west", "akash1east", "akash1noregion"}
	if len(addresses) != len(want) {
		t.Fatalf("addresses = %v, want %v", addresses, want)
	}
	for i := range want {
		if addresses[i] != want[i] {
			t.Errorf("addresses[%d] = %q, want %q", i, addresses[i], want[i])
		}
	}

	first := got.Providers[0]
	for _, tc := range []struct{ name, got, want string }{
		{"address", first.Address.ValueString(), "akash1west"},
		{"host_uri", first.HostURI.ValueString(), "https://west.example.com"},
		{"region", first.Region.ValueString(), "us-west"},
		{"country", first.Country.ValueString(), "US"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
	if !first.Online.ValueBool() {
		t.Error("online = false, want true")
	}

	// attributes is the verbatim escape hatch for everything not modelled.
	var attributes map[string]string
	if diags := first.Attributes.ElementsAs(testCtx, &attributes, false); diags.HasError() {
		t.Fatalf("attributes: %v", diags)
	}
	if attributes["tier"] != "community" || attributes["region"] != "us-west" {
		t.Errorf("attributes = %v, want the verbatim key/value pairs", attributes)
	}

	// A region-less provider is only excluded when the region filter is set.
	if got.Providers[2].Region.ValueString() != "" || !got.Providers[2].Region.IsNull() {
		t.Errorf("region = %v, want null for a provider that advertises none", got.Providers[2].Region)
	}
	if !got.Providers[2].Country.IsNull() {
		t.Errorf("country = %v, want null when the API reports none", got.Providers[2].Country)
	}
}

func TestProvidersDataSourceAddressFilter(t *testing.T) {
	addresses, _ := readProviders(t, providersDataModel{Address: types.StringValue("akash1east")})

	if len(addresses) != 1 || addresses[0] != "akash1east" {
		t.Errorf("addresses = %v, want [akash1east]", addresses)
	}
}

// TestProvidersDataSourceRegionFilter matches exactly against the advertised
// region attribute — no canonicalisation, no candidate-key search. A provider
// that advertises no region is excluded rather than guessed at, and the offline
// us-west provider stays excluded because the online default still applies.
func TestProvidersDataSourceRegionFilter(t *testing.T) {
	addresses, _ := readProviders(t, providersDataModel{Region: types.StringValue("us-west")})

	if len(addresses) != 1 || addresses[0] != "akash1west" {
		t.Errorf("addresses = %v, want [akash1west]", addresses)
	}
}

// TestProvidersDataSourceEmptyWarns keeps count/for_each over the result
// working: a filter matching nothing is a legitimate outcome of provider-
// advertised metadata, so it warns and returns an empty list.
func TestProvidersDataSourceEmptyWarns(t *testing.T) {
	client, _ := mockClient(t, map[string]http.HandlerFunc{
		"GET /v1/providers": json(http.StatusOK, providersBody),
	})

	var got providersDataModel
	resp := readData(t, &providersDataSource{client: client},
		providersDataModel{Region: types.StringValue("mars-central")}, &got)

	if resp.Diagnostics.HasError() {
		t.Fatalf("an empty result is not an error: %v", resp.Diagnostics)
	}
	if got.Providers == nil || len(got.Providers) != 0 {
		t.Errorf("providers = %v, want an empty list", got.Providers)
	}
	if resp.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("warnings = %d, want 1: %s", resp.Diagnostics.WarningsCount(), diagString(resp.Diagnostics))
	}
	if !strings.Contains(diagString(resp.Diagnostics), "mars-central") {
		t.Errorf("warning does not name the filter that matched nothing: %s", diagString(resp.Diagnostics))
	}
}

// TestProvidersDataSourceOnlineOptOut is the escape from the online-only
// default, for callers who want the full network rather than a usable one.
func TestProvidersDataSourceOnlineOptOut(t *testing.T) {
	addresses, _ := readProviders(t, providersDataModel{Online: types.BoolValue(false)})

	if len(addresses) != 4 {
		t.Errorf("addresses = %v, want all four including the offline provider", addresses)
	}
}
