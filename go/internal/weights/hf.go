package weights

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/errs"
	"github.com/aodianyun/flashcli/go/internal/paths"
	"github.com/aodianyun/flashcli/go/internal/progress"
)

const (
	hfOfficialBase = "https://huggingface.co"
	hfMirrorBase   = "https://hf-mirror.com"
)

func hfBase(endpoint string) string {
	if endpoint == "" {
		return hfOfficialBase
	}
	return strings.TrimRight(endpoint, "/")
}

func hfRevision(rev string) string {
	if strings.TrimSpace(rev) == "" {
		return "main"
	}
	return rev
}

func hfAuthHeaders() http.Header {
	h := http.Header{}
	token := envOr("HF_TOKEN", "")
	if token == "" {
		token = envOr("HUGGING_FACE_HUB_TOKEN", "")
	}
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	return h
}

// hfEndpointOrder mirrors Python download_endpoint_order. "" = official Hub.
func hfEndpointOrder(spec Spec) []string {
	if spec.Endpoint != "" {
		return []string{spec.Endpoint}
	}
	if env := strings.TrimRight(envOr("HF_ENDPOINT", ""), "/"); env != "" {
		return []string{env}
	}
	if envBool("FLASHCLI_PREFER_HF_MIRROR") && !envBool("FLASHCLI_NO_MIRROR") {
		return []string{hfMirrorBase, ""}
	}
	return []string{"", hfMirrorBase}
}

func hfReachable(ctx context.Context, base, repo, rev string) bool {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	url := base + "/api/models/" + repo + "/revision/" + rev
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode < 500
}

func filterHFEndpoints(ctx context.Context, endpoints []string, repo, rev string, quiet bool) []string {
	if envBool("FLASHCLI_SKIP_HF_PROBE") {
		return endpoints
	}
	out := make([]string, 0, len(endpoints))
	for _, ep := range endpoints {
		if ep != "" {
			out = append(out, ep)
			continue
		}
		if hfReachable(ctx, hfOfficialBase, repo, rev) {
			out = append(out, ep)
		} else if !quiet {
			progress.NoteCtx(ctx, "Skipping huggingface.co (unreachable); using mirror next ...")
		}
	}
	if len(out) > 0 {
		return out
	}
	return []string{hfMirrorBase}
}

type hfTreeEntry struct {
	Type string `json:"type"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	LFS  *struct {
		Oid string `json:"oid"`
	} `json:"lfs,omitempty"`
}

func listHFTree(ctx context.Context, base, repo, rev string, headers http.Header) ([]remoteFile, error) {
	url := base + "/api/models/" + repo + "/tree/" + rev + "?recursive=1"
	var files []remoteFile
	for url != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		for k, vs := range headers {
			for _, v := range vs {
				req.Header.Add(k, v)
			}
		}
		resp, err := HTTPClient.Do(req)
		if err != nil {
			return nil, errs.Wrap("list "+shortURL(url), err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, httpStatusError(url, resp.StatusCode)
		}
		var entries []hfTreeEntry
		err = json.NewDecoder(resp.Body).Decode(&entries)
		next := linkNext(resp.Header.Get("Link"))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("list %s: response is not JSON: %w", shortURL(url), err)
		}
		for _, e := range entries {
			if e.Type != "file" {
				continue
			}
			sha := ""
			if e.LFS != nil {
				if candidate := strings.ToLower(strings.TrimSpace(e.LFS.Oid)); isSHA256Hex(candidate) {
					sha = candidate
				}
			}
			files = append(files, remoteFile{Path: e.Path, Size: e.Size, SHA256: sha})
		}
		url = next
	}
	return files, nil
}

func linkNext(header string) string {
	for _, part := range strings.Split(header, ",") {
		seg := strings.Split(part, ";")
		if len(seg) < 2 {
			continue
		}
		if !strings.Contains(seg[1], `rel="next"`) {
			continue
		}
		u := strings.TrimSpace(seg[0])
		u = strings.TrimPrefix(u, "<")
		u = strings.TrimSuffix(u, ">")
		return u
	}
	return ""
}

func hfResolveURL(base, repo, rev, path string) string {
	return base + "/" + repo + "/resolve/" + rev + "/" + path
}

// fileHasProgress reports whether any bytes for target were already written.
// A committed file, an .incomplete prefix, or a chunk part all count.
func fileHasProgress(target string) bool {
	if info, err := os.Stat(target); err == nil && info.Size() > 0 {
		return true
	}
	if info, err := os.Stat(target + ".incomplete"); err == nil && info.Size() > 0 {
		return true
	}
	parts, _ := filepath.Glob(target + ".incomplete.part*")
	for _, part := range parts {
		if info, err := os.Stat(part); err == nil && info.Size() > 0 {
			return true
		}
	}
	return false
}

func isSHA256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, ch := range value {
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

func fileMatchesSize(target string, size int64) bool {
	info, err := os.Stat(target)
	return err == nil && !info.IsDir() && (size == 0 || info.Size() == size)
}

func verifyFileSHA256(target, want string) error {
	f, err := os.Open(target)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("sha256 mismatch: got %s, want %s", got, want)
	}
	return nil
}

func downloadHuggingFace(ctx context.Context, spec Spec, dest string, quiet, relist bool) error {
	if spec.Repo == "" {
		return errors.New("HuggingFace weights spec requires non-empty 'repo'")
	}
	headers := hfAuthHeaders()
	rev := hfRevision(spec.Revision)
	endpoints := hfEndpointOrder(spec)
	if spec.Endpoint == "" && envOr("HF_ENDPOINT", "") == "" {
		endpoints = filterHFEndpoints(ctx, endpoints, spec.Repo, rev, quiet)
	}
	maxRetries := downloadRetries()

	var attempts []string
	for _, ep := range endpoints {
		base := hfBase(ep)
		label := ep
		if label == "" {
			label = hfOfficialBase
		}
		var last error
		for attempt := 0; attempt < maxRetries; attempt++ {
			last = hfDownloadOnce(ctx, base, spec, dest, headers, rev, quiet, relist)
			if last == nil {
				return nil
			}
			if attempt+1 < maxRetries {
				if !quiet {
					progress.NoteCtx(ctx, "HuggingFace download failed (%s), retry %d/%d in %s ...",
						label, attempt+2, maxRetries, retryDelay(attempt))
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(retryDelay(attempt)):
				}
			}
		}
		attempts = append(attempts, fmt.Sprintf("  - %s: %v", label, last))
	}
	return fmt.Errorf("failed to download HuggingFace repo %q -> %s\n  attempts:\n%s\n"+
		"  hint: enable domestic mirrors (HF_ENDPOINT=https://hf-mirror.com) or check the network/proxy", spec.Repo, dest, strings.Join(attempts, "\n"))
}

func hfDownloadOnce(ctx context.Context, base string, spec Spec, dest string, headers http.Header, rev string, quiet bool, relist bool) error {
	var files []remoteFile
	oldMan, _ := readRawDownloadManifest(dest)
	if !relist {
		if man, ok := readDownloadManifestFor(dest, spec.Source, spec.Repo); ok {
			// Resume from the recorded expected set (no re-listing needed).
			files = manifestFiles(man)
		}
	}
	if files == nil {
		listed, err := listHFTree(ctx, base, spec.Repo, rev, headers)
		if err != nil {
			return err
		}
		files = listed
	}
	selected := filterFiles(files, spec.AllowPatterns)
	if len(spec.AllowPatterns) > 0 && len(selected) == 0 {
		return fmt.Errorf("no files in %s matched allow_patterns %v", spec.Repo, spec.AllowPatterns)
	}
	// Drop files/partials that do not match this source's expected set, then
	// persist the expected set before transferring so an interrupted attempt
	// stays resumable and never looks like a legacy cache.
	cleanupMismatchedDownload(dest, spec.Source, spec.Repo, oldMan, selected)
	if err := writeDownloadManifestFor(dest, spec.Source, spec.Repo, rev, selected); err != nil {
		return err
	}
	if len(manifestMissing(dest, selected)) == 0 && !relist {
		if !quiet {
			progress.NoteCtx(ctx, "Weights already cached: %s", paths.Display(dest))
		}
		return nil
	}
	if err := prepareDest(ctx, dest, quiet, spec); err != nil {
		return err
	}
	if err := ensureSpace(dest, missingBytes(dest, selected)); err != nil {
		return err
	}
	st := progress.StartWithSink("weights", spec.Repo, progress.SinkFromContext(ctx))
	var _totalBytes int64
	for _, f := range selected {
		_totalBytes += f.Size
	}
	st.Totals(len(selected), _totalBytes)

	for _, f := range selected {
		target := dest + string(os.PathSeparator) + strings.ReplaceAll(f.Path, "/", string(os.PathSeparator))
		complete := fileMatchesSize(target, f.Size)
		// An explicit pull re-verifies files that already look complete. A
		// normal run trusts the recorded size to stay offline.
		if complete && relist && f.SHA256 != "" {
			progress.NoteCtx(ctx, "verifying %s (sha256) ...", f.Path)
			if err := verifyFileSHA256(target, f.SHA256); err != nil {
				_ = os.Remove(target)
				complete = false
			}
		}
		if !complete {
			url := hfResolveURL(base, spec.Repo, rev, f.Path)
			err := downloadFileWithResume(ctx, url, target, f.Size, headers, st.Add)
			if err != nil && ctx.Err() == nil && !fileHasProgress(target) {
				// Some HuggingFace mirrors serve the resolve-cache redirect for a
				// plain resolve URL with 503/timeouts, while the same file works
				// with ?download=true. Only do this when the first attempt wrote no
				// bytes: a resumed retry would report the same prefix twice in the
				// shared progress stage (progress can exceed 100%).
				if alt := url + "?download=true"; !strings.Contains(url, "?") {
					err = downloadFileWithResume(ctx, alt, target, f.Size, headers, st.Add)
				}
			}
			if err != nil {
				return errs.Wrap("download "+f.Path, err)
			}
			if f.SHA256 != "" {
				progress.NoteCtx(ctx, "verifying %s (sha256) ...", f.Path)
				if err := verifyFileSHA256(target, f.SHA256); err != nil {
					_ = os.Remove(target)
					return errs.Wrap("verify "+f.Path, err)
				}
			}
		}
		st.FileDone()
	}
	st.Done()
	if missing := manifestMissing(dest, selected); len(missing) > 0 {
		return fmt.Errorf("Hub download completed but %d file(s) are missing or incomplete", len(missing))
	}
	return nil
}
