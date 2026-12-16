package weights

import (
	"fmt"
	"os"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/mirror"
)

// WeightSourceEnv explicitly pins the download source for multi-source weights
// blocks (those declaring `alternates`). Single-source blocks always use their
// only declared source. "auto" (or unset) follows the domestic-mirror switch:
// mirror on prefers modelscope, mirror off prefers huggingface.
const WeightSourceEnv = "FLASHCLI_WEIGHTS_SOURCE"

// SourceOverride returns the normalized explicit source override, or "" for
// auto. Invalid values fail loudly instead of silently falling back.
func SourceOverride() (string, error) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(WeightSourceEnv)))
	switch raw {
	case "", "auto":
		return "", nil
	case "huggingface", "modelscope":
		return raw, nil
	default:
		return "", fmt.Errorf("%s must be auto, huggingface, or modelscope (got %q)", WeightSourceEnv, raw)
	}
}

// PreferredSource returns the source auto/mirror selection prefers.
func PreferredSource() string {
	if mirror.Enabled() {
		return "modelscope"
	}
	return "huggingface"
}

// OrderedCandidates returns the primary and optional alternate (peers) ordered
// by the current preference. An explicit FLASHCLI_WEIGHTS_SOURCE must match a
// declared source; no silent fallback to a different source is performed.
func OrderedCandidates(spec Spec) ([]Spec, error) {
	override, err := SourceOverride()
	if err != nil {
		return nil, err
	}
	candidates := spec.CandidateSpecs()
	if len(candidates) == 0 {
		return nil, fmt.Errorf("weights spec declares no source")
	}
	if override != "" {
		found := false
		for _, c := range candidates {
			if c.Source == override {
				found = true
				break
			}
		}
		if !found {
			if len(candidates) == 1 {
				// A single-source block has no choice: its declared source wins
				// (important so a global pin for a multi-source bundle does not
				// break HF-only extra_weights / extra_pull blocks).
				return candidates, nil
			}
			return nil, fmt.Errorf("%s=%s is not declared by this weights block (declared: %s)", WeightSourceEnv, override, declaredSources(candidates))
		}
	}
	preferred := override
	if preferred == "" {
		preferred = PreferredSource()
	}
	ordered := make([]Spec, 0, len(candidates))
	for _, c := range candidates {
		if c.Source == preferred {
			ordered = append(ordered, c)
		}
	}
	for _, c := range candidates {
		if c.Source != preferred {
			ordered = append(ordered, c)
		}
	}
	if len(ordered) == 0 {
		return candidates, nil
	}
	return ordered, nil
}

// SelectedCandidate returns the source chosen for a fresh download.
func SelectedCandidate(spec Spec) (Spec, error) {
	ordered, err := OrderedCandidates(spec)
	if err != nil {
		return Spec{}, err
	}
	return ordered[0], nil
}

func declaredSources(candidates []Spec) string {
	seen := map[string]bool{}
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if c.Source == "" || seen[c.Source] {
			continue
		}
		seen[c.Source] = true
		out = append(out, c.Source)
	}
	if len(out) == 0 {
		return "(none)"
	}
	return strings.Join(out, ", ")
}
