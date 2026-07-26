package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func validateString(v validator.String, s types.String) *validator.StringResponse {
	resp := &validator.StringResponse{}
	v.ValidateString(context.Background(), validator.StringRequest{
		Path:        path.Root("attr"),
		ConfigValue: s,
	}, resp)
	return resp
}

func TestSDLValidator(t *testing.T) {
	valid := `version: "2.0"
services:
  web:
    image: nginx
`
	for _, tc := range []struct {
		name    string
		in      string
		wantErr bool
	}{
		{"valid sdl", valid, false},
		{"empty", "", true},
		{"whitespace only", "  \n\t", true},
		// YAML is all the provider checks: the API's own rejection message is
		// more accurate than any structural model kept here would be.
		{"unparseable", "version: \"2.0\"\n\tservices: [oops", true},
		{"valid yaml that is not sdl", "just: a mapping", false},
	} {
		got := validateString(sdlValidator{}, types.StringValue(tc.in)).Diagnostics.HasError()
		if got != tc.wantErr {
			t.Errorf("%s: hasError = %v, want %v", tc.name, got, tc.wantErr)
		}
	}
}

func TestEndpointValidator(t *testing.T) {
	for _, tc := range []struct {
		in      string
		wantErr bool
	}{
		{"https://console-api.akash.network", false},
		// Loopback over plain HTTP is the exemption that lets tests and local
		// mocks point the provider at an httptest server.
		{"http://127.0.0.1:8080", false},
		{"http://localhost:8080", false},
		{"http://[::1]:8080", false},
		// The API key is sent on every request; plaintext to a remote host leaks it.
		{"http://console-api.akash.network", true},
		{"https://", true},
		{"console-api.akash.network", true},
	} {
		got := validateString(endpointValidator{}, types.StringValue(tc.in)).Diagnostics.HasError()
		if got != tc.wantErr {
			t.Errorf("%q: hasError = %v, want %v", tc.in, got, tc.wantErr)
		}
	}

	// Unknown and null are somebody else's problem: Required/Optional decide that.
	for _, s := range []types.String{types.StringNull(), types.StringUnknown()} {
		if validateString(endpointValidator{}, s).Diagnostics.HasError() {
			t.Errorf("%v: want no error", s)
		}
	}
}
