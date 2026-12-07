// Package modelref resolves a FlashHub model reference to the concrete bundle
// repository that serves it. flashserver app install and the gateway share this
// logic: resolve namespace/name[:version] through the FlashHub model endpoint
// and never guess by searching.
package modelref

import (
	"context"
	"fmt"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
)

// Catalog is the FlashHub catalog method needed to resolve a model.
type Catalog interface {
	GetModel(ctx context.Context, namespace, model, version, repo, deviceID string) (flashhub.Repository, error)
}

// Result is one resolved model reference.
type Result struct {
	Requested string
	ModelName string
	Ref       string
	Owner     string
	Name      string
	Version   string
	Repo      string
}

// InvalidError marks a value that is not a namespace/name[:version] model ref.
type InvalidError struct{ Raw string }

func (e *InvalidError) Error() string {
	return fmt.Sprintf("invalid model ref %q: expected namespace/name[:version]", e.Raw)
}

// IncompleteError marks a catalog row that does not contain a bundle identity.
type IncompleteError struct{ Raw string }

func (e *IncompleteError) Error() string {
	return fmt.Sprintf("model ref %q resolved without organization/name/version", e.Raw)
}

// VersionMismatchError marks a catalog response that ignored a pinned version.
type VersionMismatchError struct {
	Raw  string
	Want string
	Got  string
}

func (e *VersionMismatchError) Error() string {
	return fmt.Sprintf("model ref %q resolved to version %q; the catalog did not honor the pinned version", e.Raw, e.Got)
}

// Resolve resolves namespace/name[:version] through the FlashHub model endpoint.
// It rejects bare names and never searches the catalog; an unknown model or
// version is an error. deviceID is optional and lets FlashHub pick the bundle
// candidate compatible with that device.
func Resolve(ctx context.Context, catalog Catalog, requested, repo, version, deviceID string) (Result, error) {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return Result{}, fmt.Errorf("model is required")
	}
	ns, name, refVersion, err := Split(requested)
	if err != nil {
		return Result{}, err
	}
	if version = strings.TrimSpace(version); version == "" {
		version = refVersion
	}

	model, err := catalog.GetModel(ctx, ns, name, version, repo, deviceID)
	if err != nil {
		return Result{}, err
	}
	owner := strings.TrimSpace(model.Organization.Name)
	if owner == "" {
		owner = strings.TrimSpace(model.Namespace)
	}
	nameOut := strings.TrimSpace(model.Name)
	modelName := strings.TrimSpace(model.ModelName)
	if modelName == "" {
		modelName = ns + "/" + name
	}
	versionOut := strings.TrimSpace(model.Version)
	if versionOut == "" {
		versionOut = strings.TrimSpace(model.LatestVersion)
	}
	if versionOut == "" {
		versionOut = version
	}
	if owner == "" || nameOut == "" || versionOut == "" {
		return Result{}, &IncompleteError{Raw: requested}
	}
	if version != "" && versionOut != version {
		return Result{}, &VersionMismatchError{Raw: requested, Want: version, Got: versionOut}
	}
	return Result{
		Requested: requested,
		ModelName: modelName,
		Ref:       owner + "/" + nameOut + ":" + versionOut,
		Owner:     owner,
		Name:      nameOut,
		Version:   versionOut,
		Repo:      owner + "/" + nameOut,
	}, nil
}

// Split parses namespace/name[:version]. A bare name, a local path, a URL, or a
// full bundle ref is not a model ref.
func Split(raw string) (ns, name, version string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", "", fmt.Errorf("model is required")
	}
	if strings.Contains(s, "://") || strings.Contains(s, "\\") {
		return "", "", "", &InvalidError{Raw: raw}
	}
	body := s
	if idx := strings.LastIndex(body, ":"); idx >= 0 {
		version = strings.TrimSpace(body[idx+1:])
		body = body[:idx]
		if version == "" {
			return "", "", "", &InvalidError{Raw: raw}
		}
	}
	parts := strings.Split(body, "/")
	if len(parts) != 2 {
		return "", "", "", &InvalidError{Raw: raw}
	}
	ns = strings.TrimSpace(parts[0])
	name = strings.TrimSpace(parts[1])
	if ns == "" || name == "" {
		return "", "", "", &InvalidError{Raw: raw}
	}
	return ns, name, version, nil
}
