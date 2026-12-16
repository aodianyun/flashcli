package manifest

import (
	"strings"
	"testing"
)

func alternatesManifest(spec map[string]any, formatVersion int) *Manifest {
	raw := map[string]any{
		"weights": spec,
	}
	if extra, ok := spec["_extra"]; ok {
		delete(spec, "_extra")
		raw["extra_weights"] = map[string]any{"sidecar": extra}
	}
	return &Manifest{FormatVersion: formatVersion, Raw: raw}
}

func hasErr(errors []string, needle string) bool {
	for _, e := range errors {
		if strings.Contains(e, needle) {
			return true
		}
	}
	return false
}

func TestWeightsAlternatesValidPair(t *testing.T) {
	for _, tc := range []struct {
		primary, alternate string
	}{
		{"huggingface", "modelscope"},
		{"modelscope", "huggingface"},
	} {
		m := alternatesManifest(map[string]any{
			"source":   primaryOr(tc.primary),
			"repo":     "org/model",
			"revision": "0123456789abcdef0123456789abcdef01234567",
			"alternates": map[string]any{
				"source":   tc.alternate,
				"repo":     "org/model",
				"revision": "89abcdef0123456789abcdef0123456789abcdef",
			},
		}, FormatVersionV4)
		if errs := validateWeightsForManifest(m, ""); len(errs) != 0 {
			t.Fatalf("%s -> %s errors = %v", tc.primary, tc.alternate, errs)
		}
	}
}

func primaryOr(s string) string { return s }

func TestWeightsAlternatesRejectsInvalidShapeAndPair(t *testing.T) {
	cases := []struct {
		name string
		spec map[string]any
		want string
	}{
		{
			name: "array is rejected",
			spec: map[string]any{
				"source": "huggingface", "repo": "org/model",
				"alternates": []any{map[string]any{"source": "modelscope", "repo": "org/model"}},
			},
			want: "single object",
		},
		{
			name: "same source is rejected",
			spec: map[string]any{
				"source": "huggingface", "repo": "org/model",
				"alternates": map[string]any{"source": "huggingface", "repo": "org/model"},
			},
			want: "must differ",
		},
		{
			name: "empty alternate source is rejected",
			spec: map[string]any{
				"source": "huggingface", "repo": "org/model",
				"alternates": map[string]any{"repo": "org/model"},
			},
			want: "alternates.source is required",
		},
		{
			name: "alt repo is required",
			spec: map[string]any{
				"source": "huggingface", "repo": "org/model",
				"alternates": map[string]any{"source": "modelscope"},
			},
			want: "alternates.repo is required",
		},
		{
			name: "url primary cannot have alternate",
			spec: map[string]any{
				"source": "url", "url": "https://example.test/model",
				"alternates": map[string]any{"source": "modelscope", "repo": "org/model"},
			},
			want: "requires source to be huggingface or modelscope",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := alternatesManifest(tc.spec, FormatVersionV4)
			errs := validateWeightsForManifest(m, "")
			if !hasErr(errs, tc.want) {
				t.Fatalf("errors = %v, want %q", errs, tc.want)
			}
		})
	}
}

func TestWeightsAlternatesRequiresV4(t *testing.T) {
	m := alternatesManifest(map[string]any{
		"source": "huggingface", "repo": "org/model",
		"alternates": map[string]any{"source": "modelscope", "repo": "org/model"},
	}, 3)
	errs := validateWeightsForManifest(m, "")
	if !hasErr(errs, "requires format_version 4") {
		t.Fatalf("errors = %v", errs)
	}
}

func TestWeightsAlternatesValidatedOnExtras(t *testing.T) {
	m := alternatesManifest(map[string]any{
		"source": "huggingface", "repo": "org/model",
		"_extra": map[string]any{
			"source": "modelscope", "repo": "org/sidecar",
			"alternates": map[string]any{"source": "modelscope", "repo": "org/sidecar"},
		},
	}, FormatVersionV4)
	errs := validateWeightsForManifest(m, "")
	if !hasErr(errs, "extra_weights.sidecar.alternates.source must differ") {
		t.Fatalf("errors = %v", errs)
	}
}
