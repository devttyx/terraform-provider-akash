package main

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"text/template"

	"gopkg.in/yaml.v3"
)

// The Terraform Registry parses the OS and architecture straight out of the
// archive filename and refuses a release whose names it cannot parse. That
// failure surfaces only after a tag is pushed and published, so these tests
// render the release templates here instead, where a mistake costs nothing.

type extraFile struct {
	Glob         string `yaml:"glob"`
	NameTemplate string `yaml:"name_template"`
}

type goreleaserConfig struct {
	Archives []struct {
		Formats      []string `yaml:"formats"`
		NameTemplate string   `yaml:"name_template"`
	} `yaml:"archives"`
	Checksum struct {
		NameTemplate string      `yaml:"name_template"`
		Algorithm    string      `yaml:"algorithm"`
		ExtraFiles   []extraFile `yaml:"extra_files"`
	} `yaml:"checksum"`
	Signs []struct {
		Artifacts string `yaml:"artifacts"`
	} `yaml:"signs"`
}

func loadGoreleaser(t *testing.T) goreleaserConfig {
	t.Helper()
	raw, err := os.ReadFile(".goreleaser.yml")
	if err != nil {
		t.Fatalf("reading .goreleaser.yml: %v", err)
	}
	var cfg goreleaserConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parsing .goreleaser.yml: %v", err)
	}
	return cfg
}

// render expands a goreleaser name template with the fields goreleaser would
// supply for a v0.1.0 linux/amd64 build.
func render(t *testing.T, tmpl string) string {
	t.Helper()
	parsed, err := template.New("name").Parse(tmpl)
	if err != nil {
		t.Fatalf("parsing template %q: %v", tmpl, err)
	}
	var out strings.Builder
	err = parsed.Execute(&out, map[string]string{
		"ProjectName": "terraform-provider-akash",
		"Version":     "0.1.0",
		"Tag":         "v0.1.0",
		"Os":          "linux",
		"Arch":        "amd64",
	})
	if err != nil {
		t.Fatalf("rendering template %q: %v", tmpl, err)
	}
	return out.String()
}

func TestArchiveNameIsRegistryConventional(t *testing.T) {
	cfg := loadGoreleaser(t)
	if len(cfg.Archives) != 1 {
		t.Fatalf("expected exactly one archive definition, got %d", len(cfg.Archives))
	}
	archive := cfg.Archives[0]

	// The registry serves zips and nothing else.
	if len(archive.Formats) != 1 || archive.Formats[0] != "zip" {
		t.Errorf("archive formats = %v, want [zip]", archive.Formats)
	}

	const want = "terraform-provider-akash_0.1.0_linux_amd64"
	if got := render(t, archive.NameTemplate); got != want {
		t.Errorf("archive name = %q, want %q (the registry parses os/arch out of this name and a v prefix breaks it)", got, want)
	}
}

// TestChecksumsAreNamedAndSigned covers the other half of what the registry
// downloads: it fetches SHA256SUMS by an exact name, verifies the detached
// signature against the registered GPG key, and looks up the manifest's digest
// inside that same file. Any one of the three missing means the version is
// published but uninstallable.
func TestChecksumsAreNamedAndSigned(t *testing.T) {
	cfg := loadGoreleaser(t)

	const want = "terraform-provider-akash_0.1.0_SHA256SUMS"
	if got := render(t, cfg.Checksum.NameTemplate); got != want {
		t.Errorf("checksum file = %q, want %q", got, want)
	}
	if cfg.Checksum.Algorithm != "sha256" {
		t.Errorf("checksum algorithm = %q, want sha256", cfg.Checksum.Algorithm)
	}

	// The manifest declares the protocol version. It is checksummed alongside
	// the archives, so it has to be in the checksum step's extra_files.
	const wantManifest = "terraform-provider-akash_0.1.0_manifest.json"
	found := false
	for _, f := range cfg.Checksum.ExtraFiles {
		if render(t, f.NameTemplate) == wantManifest {
			found = true
		}
	}
	if !found {
		t.Errorf("no checksummed extra file renders to %q; the registry cannot verify the manifest", wantManifest)
	}

	if len(cfg.Signs) != 1 || cfg.Signs[0].Artifacts != "checksum" {
		t.Errorf("signs = %+v, want exactly one entry signing the checksum", cfg.Signs)
	}
}

// pushTrigger is the `on.push` block of a GitHub workflow.
type pushTrigger struct {
	Tags     []string `yaml:"tags"`
	Branches []string `yaml:"branches"`
}

// loadTriggers returns a workflow's push trigger and the names of every event
// that can start it. The names need their own pass: a bare `workflow_dispatch:`
// carries no value for a typed field to bind to, so it would read as absent.
func loadTriggers(t *testing.T, path string) (pushTrigger, []string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}

	var typed struct {
		On struct {
			Push pushTrigger `yaml:"push"`
		} `yaml:"on"`
	}
	if err := yaml.Unmarshal(raw, &typed); err != nil {
		t.Fatalf("parsing %s: %v", path, err)
	}

	var events struct {
		On map[string]any `yaml:"on"`
	}
	if err := yaml.Unmarshal(raw, &events); err != nil {
		t.Fatalf("parsing %s: %v", path, err)
	}

	return typed.On.Push, slices.Sorted(maps.Keys(events.On))
}

// TestReleaseWorkflowFiresOnVersionTagsOnly pins the release trigger. Firing on
// a branch push instead would try to cut a release from every commit on main,
// and a published release cannot be withdrawn from the registry.
func TestReleaseWorkflowFiresOnVersionTagsOnly(t *testing.T) {
	push, events := loadTriggers(t, ".github/workflows/release.yml")

	if !slices.Equal(events, []string{"push"}) {
		t.Errorf("release triggers = %v, want [push] only", events)
	}
	if !slices.Equal(push.Tags, []string{"v*.*.*"}) {
		t.Errorf("release push tags = %v, want [v*.*.*]", push.Tags)
	}
	if len(push.Branches) != 0 {
		t.Errorf("release fires on branches %v; it must only fire on a version tag", push.Branches)
	}
}

// TestAcceptanceWorkflowIsManualOnly is the CI-side half of the paid-test gate.
// The suite creates real deployments against real credits, so a push, schedule,
// or pull_request trigger here would bill the account on every commit — and on
// every commit from a fork. A human pressing the button is the only way in.
func TestAcceptanceWorkflowIsManualOnly(t *testing.T) {
	_, events := loadTriggers(t, ".github/workflows/acceptance.yml")

	if !slices.Equal(events, []string{"workflow_dispatch"}) {
		t.Errorf("paid acceptance triggers = %v, want [workflow_dispatch] only — anything else spends real AKT unattended", events)
	}
}

// secretRef finds every ${{ secrets.NAME }} reference in a workflow.
var secretRef = regexp.MustCompile(`secrets\.([A-Z0-9_]+)`)

// TestReleasingDocNamesEverySecret keeps the publication handoff honest. The
// user adds these secrets by hand from RELEASING.md, and a secret the doc
// forgets to mention is only discovered when the v0.1.0 tag fails to sign —
// after the tag is pushed, which is the one step that cannot be taken back.
func TestReleasingDocNamesEverySecret(t *testing.T) {
	doc, err := os.ReadFile("RELEASING.md")
	if err != nil {
		t.Fatalf("reading RELEASING.md: %v", err)
	}

	for _, wf := range []string{".github/workflows/release.yml", ".github/workflows/acceptance.yml"} {
		raw, err := os.ReadFile(wf)
		if err != nil {
			t.Fatalf("reading %s: %v", wf, err)
		}
		for _, m := range secretRef.FindAllStringSubmatch(string(raw), -1) {
			name := m[1]
			// GITHUB_TOKEN is minted by Actions; there is nothing to add.
			if name == "GITHUB_TOKEN" {
				continue
			}
			// Whole-token match. A substring test would accept a doc that
			// says GPG_PASSPHRASE for a workflow that reads PASSPHRASE —
			// which is exactly the typo that leaves a release unsigned.
			named := regexp.MustCompile(`\b` + name + `\b`).Match(doc)
			if !named {
				t.Errorf("%s reads secret %s, but RELEASING.md never tells the user to add it under that exact name", wf, name)
			}
		}
	}
}
