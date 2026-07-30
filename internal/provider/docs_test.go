package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const docsDir = "../../docs"

func TestDocsCoverSharpEdges(t *testing.T) {
	for _, tc := range []struct {
		topic  string
		file   string
		marker string
	}{
		{"max_bid_price denom is matched literally", "resources/deployment.md", "never a conversion"},
		{"a mismatched denom is a hard error", "resources/deployment.md", "mismatched denom is an error"},
		{"out-of-band SDL drift is invisible", "resources/deployment.md", "out-of-band"},
		{"closed deployments leave state", "resources/deployment.md", "removed from state"},
		{"import cannot recover the SDL", "resources/deployment.md", "cannot recover"},
		{"import is documented at all", "resources/deployment.md", "## Import"},
		{"the provider attribute is named selected_provider", "resources/deployment.md", "selected_provider"},
		{"SDL secrets reach state", "resources/deployment.md", "Stored in state"},
		{"deployments cost real money", "resources/deployment.md", "real money"},
		{"deployments cost real money", "index.md", "real money"},
		{"region metadata is provider-advertised", "data-sources/providers.md", "provider-advertised"},
		{"a region filter can legitimately match nothing", "data-sources/providers.md", "legitimately"},
	} {
		t.Run(tc.topic+" ("+tc.file+")", func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join(docsDir, tc.file))
			if err != nil {
				t.Fatalf("read docs: %v", err)
			}
			if !strings.Contains(string(body), tc.marker) {
				t.Errorf("%s does not document %q — no %q in the generated page", tc.file, tc.topic, tc.marker)
			}
		})
	}
}
