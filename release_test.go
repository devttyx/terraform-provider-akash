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

	if len(archive.Formats) != 1 || archive.Formats[0] != "zip" {
		t.Errorf("archive formats = %v, want [zip]", archive.Formats)
	}

	const want = "terraform-provider-akash_0.1.0_linux_amd64"
	if got := render(t, archive.NameTemplate); got != want {
		t.Errorf("archive name = %q, want %q (the registry parses os/arch out of this name and a v prefix breaks it)", got, want)
	}
}

func TestChecksumsAreNamedAndSigned(t *testing.T) {
	cfg := loadGoreleaser(t)

	const want = "terraform-provider-akash_0.1.0_SHA256SUMS"
	if got := render(t, cfg.Checksum.NameTemplate); got != want {
		t.Errorf("checksum file = %q, want %q", got, want)
	}
	if cfg.Checksum.Algorithm != "sha256" {
		t.Errorf("checksum algorithm = %q, want sha256", cfg.Checksum.Algorithm)
	}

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

type pushTrigger struct {
	Tags     []string `yaml:"tags"`
	Branches []string `yaml:"branches"`
}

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

func TestAcceptanceWorkflowIsManualOnly(t *testing.T) {
	_, events := loadTriggers(t, ".github/workflows/acceptance.yml")

	if !slices.Equal(events, []string{"workflow_dispatch"}) {
		t.Errorf("paid acceptance triggers = %v, want [workflow_dispatch] only — anything else spends real AKT unattended", events)
	}
}

var secretRef = regexp.MustCompile(`secrets\.([A-Z0-9_]+)`)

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
			if name == "GITHUB_TOKEN" {
				continue
			}
			named := regexp.MustCompile(`\b` + name + `\b`).Match(doc)
			if !named {
				t.Errorf("%s reads secret %s, but RELEASING.md never tells the user to add it under that exact name", wf, name)
			}
		}
	}
}
