package modelref

import (
	"context"
	"errors"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/flashhub"
)

type fakeCatalog struct {
	repo flashhub.Repository
	err  error
	got  [5]string
}

func (f *fakeCatalog) GetModel(_ context.Context, namespace, model, version, repo, deviceID string) (flashhub.Repository, error) {
	f.got = [5]string{namespace, model, version, repo, deviceID}
	return f.repo, f.err
}

func TestResolveNamespacedModel(t *testing.T) {
	repo := flashhub.Repository{Name: "gemma4_e2b_it", Version: "1.0.1"}
	repo.Organization.Name = "xym"
	c := &fakeCatalog{repo: repo}
	got, err := Resolve(context.Background(), c, "google/gemma-4-E2B-it:1.0.1", "", "", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Ref != "xym/gemma4_e2b_it:1.0.1" || got.Owner != "xym" || got.Name != "gemma4_e2b_it" {
		t.Fatalf("resolved = %+v", got)
	}
	if c.got != [5]string{"google", "gemma-4-E2B-it", "1.0.1", "", "dev-1"} {
		t.Fatalf("catalog call = %v", c.got)
	}
}

func TestResolveRejectsBareName(t *testing.T) {
	if _, err := Resolve(context.Background(), &fakeCatalog{}, "gemma4_e2b_it", "", "", ""); err == nil {
		t.Fatal("bare name must be rejected")
	} else {
		var invalid *InvalidError
		if !errors.As(err, &invalid) {
			t.Fatalf("err = %T %v", err, err)
		}
	}
}

func TestResolveRejectsPinnedVersionMismatch(t *testing.T) {
	repo := flashhub.Repository{Name: "gemma4_e2b_it", Version: "1.0.2"}
	repo.Organization.Name = "xym"
	_, err := Resolve(context.Background(), &fakeCatalog{repo: repo}, "google/gemma-4-E2B-it:1.0.1", "", "", "")
	var mismatch *VersionMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("err = %T %v", err, err)
	}
}

func TestResolveRejectsIncompleteRow(t *testing.T) {
	_, err := Resolve(context.Background(), &fakeCatalog{repo: flashhub.Repository{Name: "gemma4_e2b_it"}}, "google/gemma-4-E2B-it", "", "", "")
	var incomplete *IncompleteError
	if !errors.As(err, &incomplete) {
		t.Fatalf("err = %T %v", err, err)
	}
}
