package server

import (
	"regexp"
	"strings"
	"testing"
)

var (
	openapiPathRe = regexp.MustCompile(`(?m)^  (/[^:\n]+):\s*$`)
	pathVarRe     = regexp.MustCompile(`\{[^}]+\}`)
)

func normalizeDocPath(path string) string {
	return pathVarRe.ReplaceAllString(strings.TrimSpace(path), "{x}")
}

// TestGeneratedDocsCoverOpenAPI guarantees that /docs is rendered from the
// authoritative openapi.yaml and includes every path in it. There is no second
// hand-written route list to drift.
func TestGeneratedDocsCoverOpenAPI(t *testing.T) {
	openapi := map[string]bool{}
	var rawPaths []string
	for _, match := range openapiPathRe.FindAllStringSubmatch(string(openapiDoc), -1) {
		openapi[normalizeDocPath(match[1])] = true
		rawPaths = append(rawPaths, strings.TrimSpace(match[1]))
	}
	if len(openapi) < 30 {
		t.Fatalf("parsed only %d OpenAPI paths", len(openapi))
	}
	docs := renderOpenAPIDocs()
	for _, path := range rawPaths {
		if !strings.Contains(docs, path) {
			t.Errorf("generated docs is missing OpenAPI path %s", path)
		}
	}
	for _, required := range []string{
		"/v1/models", "/v1/chat/completions", "/api/v1/models",
		"/api/v1/models/preload", "/api/v1/models/unload", "/api/v1/models/clean",
		"/api/v1/catalog", "/api/v1/ws", "/api/v1/system", "/api/v1/settings",
	} {
		if !strings.Contains(docs, required) {
			t.Errorf("generated docs is missing required route %s", required)
		}
	}
	if strings.Contains(docs, "1.0.6.2026.11.06") || strings.Contains(docs, "1 Hz") {
		t.Fatal("generated docs contains stale boilerplate")
	}
}
