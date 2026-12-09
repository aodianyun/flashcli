package flashhub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// AppsBase is the FlashHub application API base (…/api/v1/apps), derived from
// the repos API base.
func AppsBase() string {
	base := strings.TrimRight(APIBase(), "/")
	base = strings.TrimSuffix(base, "/repos")
	return base + "/apps"
}

// AppRef is a FlashHub application reference: name[:version]. Applications are
// globally keyed by name; the publishing user is display-only metadata.
type AppRef struct {
	Name    string
	Version string
}

func (r AppRef) String() string {
	s := r.Name
	if r.Version != "" {
		s += ":" + r.Version
	}
	return s
}

// ParseAppRef parses name[:version].
func ParseAppRef(raw string) (AppRef, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return AppRef{}, fmt.Errorf("empty application ref")
	}
	ref := AppRef{}
	if i := strings.LastIndex(s, ":"); i > 0 {
		ref.Version = strings.TrimSpace(s[i+1:])
		s = s[:i]
	}
	name := strings.TrimSpace(s)
	if name == "" {
		return AppRef{}, fmt.Errorf("application ref %q needs a name", raw)
	}
	if strings.Contains(name, "/") {
		return AppRef{}, fmt.Errorf("invalid application ref %q (expected name[:version]; namespaces are not supported)", raw)
	}
	ref.Name = name
	return ref, nil
}

// appEnvelope is the FlashHub API response wrapper.
type appEnvelope struct {
	Code    *int            `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// FetchAppManifest downloads the application manifest for ref. FlashHub keys
// applications by name only: `apps/{name}` or `apps/{name}:{version}`.
func (c *Client) FetchAppManifest(ctx context.Context, ref AppRef) ([]byte, error) {
	if ref.Name == "" {
		return nil, fmt.Errorf("application ref needs a name")
	}
	path := ref.Name
	if ref.Version != "" {
		path += ":" + ref.Version
	}
	blob, err := c.get(ctx, AppsBase()+"/"+path)
	if err != nil {
		return nil, err
	}
	var env appEnvelope
	if err := json.Unmarshal(blob, &env); err != nil {
		return nil, fmt.Errorf("FlashHub application response is not JSON: %w", err)
	}
	if env.Code != nil && *env.Code != 0 {
		return nil, fmt.Errorf("FlashHub application error (code=%d): %s", *env.Code, env.Message)
	}
	if len(env.Data) == 0 {
		return nil, fmt.Errorf("FlashHub returned no manifest for %q", ref.String())
	}
	return env.Data, nil
}
