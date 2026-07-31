package provider

import (
	"context"
	"net"
	"net/url"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"gopkg.in/yaml.v3"
)

var _ validator.String = depositValidator{}

type depositValidator struct{}

func (depositValidator) Description(context.Context) string {
	return "must be a positive decimal number, e.g. \"5\" or \"0.5\""
}

func (v depositValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

// depositRe admits exactly the plain decimals that are valid JSON numbers, so
// the create request can never fail to marshal.
var depositRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

func (depositValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	s := req.ConfigValue.ValueString()
	if !depositRe.MatchString(s) || !strings.ContainsAny(s, "123456789") {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid deposit",
			"deposit must be a positive decimal number such as \"5\" or \"0.5\", got "+req.ConfigValue.String())
	}
}

var _ validator.String = sdlValidator{}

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
