package server

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/version"
)

var openapiPathRe = regexp.MustCompile(`(?m)^  (/[^:\n]+):\s*$`)

// TestDocsPageUsesOpenAPI guarantees that /docs renders the embedded Swagger
// UI against the authoritative /openapi.yaml. There is no second hand-written
// route list, parameter table, or schema copy to drift.
func TestDocsPageUsesOpenAPI(t *testing.T) {
	docs := renderOpenAPIDocs()
	for _, want := range []string{
		"/ui/swagger/swagger-ui.css",
		"/ui/swagger/swagger-ui-bundle.js",
		`url: "/openapi.yaml"`,
		"FlashServer API",
	} {
		if !strings.Contains(docs, want) {
			t.Errorf("docs page is missing %q", want)
		}
	}
	for _, name := range []string{
		"swagger/swagger-ui.css",
		"swagger/swagger-ui-bundle.js",
		"swagger/LICENSE",
	} {
		blob, err := readWeb(name)
		if err != nil || len(blob) == 0 {
			t.Fatalf("embedded docs asset %s: %v (%d bytes)", name, err, len(blob))
		}
	}

	paths := openapiPathRe.FindAllStringSubmatch(string(openapiDoc), -1)
	if len(paths) < 30 {
		t.Fatalf("parsed only %d OpenAPI paths", len(paths))
	}
	if strings.Contains(string(openapiDoc), "$REPLACE") {
		t.Fatal("openapi.yaml contains a placeholder")
	}
}

func TestOpenAPIServesRunningVersion(t *testing.T) {
	blob := openAPIBytes()
	if !bytes.Contains(blob, []byte("  version: "+version.Version+"\n")) {
		t.Fatalf("openapi.yaml does not serve the running version %s", version.Version)
	}
	if bytes.Contains(blob, []byte("  version: 1.0.12.20261130")) {
		t.Fatal("openapi.yaml still serves the previous release version")
	}
}
