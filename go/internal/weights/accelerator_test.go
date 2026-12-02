package weights

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/aodianyun/flashcli/go/internal/m314dl"
)

type fakeAccelerator struct {
	dest   string
	data   []byte
	addErr error
	added  atomic.Bool
	closed atomic.Bool
}

func (f *fakeAccelerator) Add(_ context.Context, _ string, _ []string) (int64, error) {
	f.added.Store(true)
	if f.addErr != nil {
		return 0, f.addErr
	}
	if err := os.WriteFile(f.dest, f.data, 0o644); err != nil {
		return 0, err
	}
	return 1, nil
}

func (f *fakeAccelerator) Jobs(context.Context) ([]m314dl.Job, error) {
	return []m314dl.Job{{ID: 1, State: "done", Progress: "100.0% | 2/2 segs | 2MiB | 1MiB/s"}}, nil
}

func (f *fakeAccelerator) Job(context.Context, int64) (m314dl.Job, error) {
	return m314dl.Job{ID: 1, State: "done"}, nil
}

func (f *fakeAccelerator) Stop(context.Context, int64) error { return nil }
func (f *fakeAccelerator) Close()                            { f.closed.Store(true) }

func withFakeAccelerator(t *testing.T, f *fakeAccelerator) {
	t.Helper()
	old := startAccelerator
	startAccelerator = func(context.Context) (accelerator, error) { return f, nil }
	t.Cleanup(func() { startAccelerator = old })
}

func TestAcceleratorBytes(t *testing.T) {
	size := int64(1000)
	cases := map[string]int64{
		" 0.0% | 0/1 segs | 0B":                 0,
		" 42.5% | 1/2 segs | 425MiB | 10MiB/s":  425,
		"100.0% | 2/2 segs | 1000MiB | 10MiB/s": 1000,
		"no percentage":                         0,
	}
	for line, want := range cases {
		if got := acceleratorBytes(line, size); got != want {
			t.Errorf("acceleratorBytes(%q) = %d, want %d", line, got, want)
		}
	}
}

func TestAcceleratorEligible(t *testing.T) {
	t.Setenv("FLASHCLI_DOWNLOAD_ACCEL_MIN_MIB", "1")
	dir := t.TempDir()
	dest := filepath.Join(dir, "model.safetensors")

	if acceleratorEligible(dest, 0, 1<<19) {
		t.Error("small file should not be eligible")
	}
	if !acceleratorEligible(dest, 0, 2<<20) {
		t.Error("fresh large file should be eligible")
	}
	if err := os.WriteFile(chunkPath(dest, 0), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if acceleratorEligible(dest, 0, 2<<20) {
		t.Error("built-in part file must disable the accelerator")
	}
	_ = os.Remove(chunkPath(dest, 0))
	if acceleratorEligible(dest, 1<<20, 2<<20) {
		t.Error("partial file without m314dl state must not be eligible")
	}
	if err := os.WriteFile(acceleratorStatePath(dest), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !acceleratorEligible(dest, 1<<20, 2<<20) {
		t.Error("partial file with m314dl state should resume with m314dl")
	}
}

func TestDownloadWithM314DLFinalizes(t *testing.T) {
	data := bytes.Repeat([]byte("a"), 2<<20)
	dest := filepath.Join(t.TempDir(), "model.safetensors")
	f := &fakeAccelerator{dest: acceleratorTmpPath(dest), data: data}
	withFakeAccelerator(t, f)

	var got atomic.Int64
	reported, err := downloadWithM314DL(context.Background(), "https://example/x", dest, int64(len(data)), nil, func(n int) {
		got.Add(int64(n))
	})
	if err != nil {
		t.Fatal(err)
	}
	if reported != int64(len(data)) || got.Load() != int64(len(data)) {
		t.Fatalf("reported = %d, onBytes = %d, want %d", reported, got.Load(), len(data))
	}
	body, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, data) {
		t.Fatal("downloaded data mismatch")
	}
	for _, path := range []string{acceleratorTmpPath(dest), acceleratorStatePath(dest)} {
		if _, err := os.Stat(path); err == nil {
			t.Fatalf("%s left behind", path)
		}
	}
	if !f.closed.Load() {
		t.Fatal("accelerator not closed")
	}
}

func TestDownloadFallsBackWhenAcceleratorFails(t *testing.T) {
	t.Setenv("FLASHCLI_DOWNLOAD_ACCEL_MIN_MIB", "1")
	t.Setenv("FLASHCLI_DOWNLOAD_CONNECTIONS", "1")
	t.Setenv("FLASHCLI_DOWNLOAD_PARALLEL_MIN_MIB", "1")
	data := bytes.Repeat([]byte("b"), 2<<20)
	srv := httptest.NewServer(&rangeTestServer{data: data})
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "model.safetensors")
	f := &fakeAccelerator{addErr: os.ErrDeadlineExceeded}
	withFakeAccelerator(t, f)

	if err := downloadFileWithResume(context.Background(), srv.URL, dest, int64(len(data)), nil, nil); err != nil {
		t.Fatal(err)
	}
	if !f.added.Load() {
		t.Fatal("accelerator was not attempted")
	}
	body, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, data) {
		t.Fatal("fallback download mismatch")
	}
}
