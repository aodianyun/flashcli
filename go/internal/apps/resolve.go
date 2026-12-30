package apps

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
	"github.com/aodianyun/flashcli/go/internal/modelref"
	"github.com/aodianyun/flashcli/go/internal/modelview"
)

// ResolveBundleRef maps an application model ref (the manifest's `model`, or
// the legacy `bundle` alias) to a concrete FlashHub bundle ref. The ref must be
// namespace/name[:version]; a missing version resolves to the latest published
// version. Resolution and the device-scoped alias cache are shared with the
// gateway.
func ResolveBundleRef(ctx context.Context, refStr string) (string, error) {
	return resolveBundleRef(ctx, refStr, strings.TrimSpace(os.Getenv("FLASHCLI_DEVICE_ID")))
}

func (s *Service) resolveBundleRef(ctx context.Context, refStr string) (string, error) {
	deviceID := ""
	if s.DeviceID != nil {
		deviceID = s.DeviceID(ctx)
	}
	return resolveBundleRef(ctx, refStr, deviceID)
}

func resolveBundleRef(ctx context.Context, refStr, deviceID string) (string, error) {
	raw := strings.TrimSpace(refStr)
	if raw == "" {
		return raw, nil
	}
	if localModelPath(raw) {
		return raw, nil
	}
	cache := modelref.OpenCache(modelref.DefaultCachePath(), deviceID)
	if entry, ok := cache.Get(raw, ""); ok {
		return entry.Ref, nil
	}
	// Local-first: an app manifest model id that already has a cached bundle
	// marker for this device resolves without a catalog request, matching the
	// gateway and management resolver.
	if local, ok := modelview.LocalModel(raw, modelref.DeviceTag(deviceID)); ok {
		return local.Ref, nil
	}
	resolved, err := modelref.Resolve(ctx, flashhub.NewClient(), raw, "", "", deviceID)
	if err != nil {
		return raw, fmt.Errorf("cannot resolve model ref %q: %w", raw, err)
	}
	cache.Put(raw, "", modelref.CacheEntry{
		Requested: resolved.Requested, ModelName: resolved.ModelName, Ref: resolved.Ref, Owner: resolved.Owner,
		Name: resolved.Name, Version: resolved.Version, Repo: resolved.Repo,
		ResolvedAt: time.Now().UTC(),
	})
	return resolved.Ref, nil
}

// splitAppModelID splits a manifest external model id.
func splitAppModelID(raw string) (name, version string, ok bool) {
	ns, model, ver, err := modelref.Split(strings.TrimSpace(raw))
	if err != nil || ns == "" || model == "" {
		return "", "", false
	}
	return ns + "/" + model, ver, true
}

// localModelPath reports values that are intentionally passed through instead
// of being resolved through FlashHub: local bundle directories and URLs.
func localModelPath(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "://") || strings.Contains(s, "\\") {
		return true
	}
	if strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "bundles/") {
		return true
	}
	return len(s) >= 3 && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) && s[1] == ':' && (s[2] == '/' || s[2] == '\\')
}

// resolveBundles resolves every manifest model ref before planning/preparing.
// The mapping stays internal: progress/job output names the model id only.
func (s *Service) resolveBundles(ctx context.Context, refs []string) ([]string, error) {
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
			return nil, fmt.Errorf("model ref %q resolved to an empty value", item)
		}
		resolved[i] = value
	}
	return resolved, nil
}
