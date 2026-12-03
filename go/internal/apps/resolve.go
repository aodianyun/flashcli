package apps

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
)

// ResolveBundleRef maps an application manifest model ref to a concrete
// FlashHub bundle ref. The manifest uses [namespace/]name[:version]; a
// missing version resolves to the latest published version.
//
// Legacy manifests containing a bundle ref (for example
// xym/gemma4_e2b_it:1.0.1) keep working: the catalog lookup first checks the
// model endpoint and then searches by repository name, and an unresolved
// versioned ref falls back to the input unchanged.
func ResolveBundleRef(ctx context.Context, refStr string) (string, error) {
	raw := strings.TrimSpace(refStr)
	if raw == "" {
		return raw, nil
	}
	ns, name, version, ok := parseModelRef(raw)
	if !ok {
		return raw, nil
	}

	client := flashhub.NewClient()
	var repo *flashhub.Repository
	if ns != "" {
		got, err := client.GetModel(ctx, ns, name, version, "")
		if err == nil {
			repo = &got
		}
	}
	if repo == nil {
		// The catalog's /models/{namespace}/{name} endpoint keys on upstream
		// model names. A legacy bundle ref or a bare name needs the search list.
		list, _, _, err := client.ListModels(ctx, "", name, 0, "", 1, 20)
		if err == nil {
			for i := range list {
				candidate := &list[i]
				if candidate.Name != name && candidate.ModelName != name && candidate.ModelName != strings.TrimPrefix(ns+"/"+name, "/") {
					continue
				}
				if version != "" && candidate.Version != version && candidate.LatestVersion != version {
					continue
				}
				repo = candidate
				break
			}
		}
	}
	if repo == nil {
		if ns != "" && version != "" {
			// A versioned legacy bundle ref may simply not be in the catalog;
			// preserve it for the existing repo-API path.
			return raw, nil
		}
		return raw, fmt.Errorf("cannot resolve model ref %q in the FlashHub catalog", raw)
	}

	org := strings.TrimSpace(repo.Organization.Name)
	if org == "" {
		org = strings.TrimSpace(repo.Namespace)
	}
	nameOut := strings.TrimSpace(repo.Name)
	versionOut := strings.TrimSpace(repo.Version)
	if versionOut == "" {
		versionOut = strings.TrimSpace(repo.LatestVersion)
	}
	if versionOut == "" {
		versionOut = version
	}
	if versionOut == "" {
		// Catalog search rows often omit version but include model_name; the
		// model endpoint returns the latest concrete version.
		versionOut = latestModelVersion(ctx, client, repo)
	}
	if org == "" || nameOut == "" || versionOut == "" {
		if ns != "" && version != "" {
			return raw, nil
		}
		return raw, fmt.Errorf("model ref %q resolved without organization/name/version", raw)
	}
	return org + "/" + nameOut + ":" + versionOut, nil
}

func latestModelVersion(ctx context.Context, client *flashhub.Client, repo *flashhub.Repository) string {
	modelName := strings.TrimSpace(repo.ModelName)
	if modelName == "" {
		return ""
	}
	idx := strings.LastIndex(modelName, "/")
	if idx <= 0 || idx == len(modelName)-1 {
		return ""
	}
	got, err := client.GetModel(ctx, modelName[:idx], modelName[idx+1:], "", "")
	if err != nil {
		return ""
	}
	if v := strings.TrimSpace(got.Version); v != "" {
		return v
	}
	return strings.TrimSpace(got.LatestVersion)
}

// parseModelRef accepts [namespace/]name[:version]. Local paths and URLs are
// not model refs and are returned as unsupported.
func parseModelRef(raw string) (ns, name, version string, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "://") || strings.Contains(s, "\\") {
		return "", "", "", false
	}
	if strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "bundles/") {
		return "", "", "", false
	}
	if len(s) >= 3 && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) && s[1] == ':' && (s[2] == '/' || s[2] == '\\') {
		return "", "", "", false
	}
	body := s
	if idx := strings.LastIndex(body, ":"); idx >= 0 {
		version = strings.TrimSpace(body[idx+1:])
		body = body[:idx]
	}
	parts := strings.Split(body, "/")
	switch len(parts) {
	case 1:
		name = strings.TrimSpace(parts[0])
	case 2:
		ns = strings.TrimSpace(parts[0])
		name = strings.TrimSpace(parts[1])
	default:
		return "", "", "", false
	}
	if name == "" {
		return "", "", "", false
	}
	return ns, name, version, true
}

// resolveBundles resolves every manifest ref before planning/preparing models.
// A resolution error is fatal only for a versionless/bare model ref; a
// versioned legacy bundle ref is returned unchanged by ResolveBundleRef.
func (s *Service) resolveBundles(ctx context.Context, out io.Writer, refs []string) ([]string, error) {
	resolved := make([]string, len(refs))
	for i, item := range refs {
		resolved[i] = item
		if s.Resolve == nil {
			continue
		}
		value, err := s.Resolve(ctx, item)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(value) == "" {
			continue
		}
		resolved[i] = value
		if value != item {
			_, _ = out.Write([]byte("Model:       " + item + " -> " + value + "\n"))
		}
	}
	return resolved, nil
}
