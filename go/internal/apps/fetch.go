package apps

import (
	"context"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
)

// Manifest downloads and validates an application manifest through the
// service's Fetch implementation. Both the CLI and flashserver use this path so
// validation and test injection cannot diverge.
func (s *Service) Manifest(ctx context.Context, ref flashhub.AppRef) (*Manifest, []byte, error) {
	raw, err := s.Fetch(ctx, ref)
	if err != nil {
		return nil, nil, err
	}
	m, err := Parse(raw)
	if err != nil {
		return nil, nil, err
	}
	return m, raw, nil
}
