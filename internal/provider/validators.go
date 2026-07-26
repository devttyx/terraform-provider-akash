package provider

import (
	"context"
	"net"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"gopkg.in/yaml.v3"
)

var _ validator.String = sdlValidator{}

// sdlValidator checks that the SDL is non-empty and parses as YAML — nothing
// more. A structural model kept here would drift from the real SDL, and the
// API's own rejection names the offending group and service more precisely
// than this provider could.
type sdlValidator struct{}

func (sdlValidator) Description(context.Context) string {
	return "must be non-empty and parse as YAML"
}

func (v sdlValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v sdlValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	sdl := req.ConfigValue.ValueString()
	if strings.TrimSpace(sdl) == "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Empty SDL", "sdl must not be empty.")
		return
	}
	var any any
	if err := yaml.Unmarshal([]byte(sdl), &any); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid SDL", "sdl must parse as YAML: "+err.Error())
	}
}

var _ validator.String = endpointValidator{}

// endpointValidator requires HTTPS. The API key travels on every request, so a
// plaintext endpoint leaks it — except to loopback, which is exempt so tests
// and local mocks can point the provider at an httptest server.
type endpointValidator struct{}

func (endpointValidator) Description(context.Context) string {
	return "must be an https:// URL, or an http:// URL on a loopback host"
}

func (v endpointValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v endpointValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	raw := req.ConfigValue.ValueString()
	u, err := url.Parse(raw)
	if err == nil && u.Host != "" {
		if u.Scheme == "https" {
			return
		}
		if u.Scheme == "http" && isLoopback(u.Hostname()) {
			return
		}
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Invalid endpoint URL",
		"endpoint must be an https:// URL (http:// is permitted only for loopback hosts), got "+raw)
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
