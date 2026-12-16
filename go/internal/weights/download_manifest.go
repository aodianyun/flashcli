package weights

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/errs"
)

// downloadManifestName records the expected remote file set for a weights
// destination. It is the host's download-completeness contract and is
// independent of any bundle-declared readiness rules.
const downloadManifestName = ".flashcli_download.json"

type downloadManifest struct {
	Source   string             `json:"source,omitempty"`
	Repo     string             `json:"repo"`
	Revision string             `json:"revision"`
	Files    []manifestFileMeta `json:"files"`
}

type manifestFileMeta struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
}

func downloadManifestPath(dest string) string {
	return filepath.Join(dest, downloadManifestName)
}

// isDownloadMetadata reports host bookkeeping files that must never satisfy a
// bundle's allow_patterns / require_any_patterns readiness check.
func isDownloadMetadata(name string) bool {
	return name == downloadManifestName ||
		name == incompleteMarker ||
		isDownloadPartFile(name) ||
		strings.HasPrefix(name, downloadManifestName+".tmp-")
}

func readRawDownloadManifest(dest string) (*downloadManifest, bool) {
	blob, err := os.ReadFile(downloadManifestPath(dest))
	if err != nil {
		return nil, false
	}
	var m downloadManifest
	if json.Unmarshal(blob, &m) != nil || len(m.Files) == 0 {
		return nil, false
	}
	return &m, true
}

// readDownloadManifest loads the manifest for dest if it belongs to repo.
// Revision is intentionally not part of the match: bundles pin immutable
// revisions, and ModelScope may resolve a fallback revision name.
func readDownloadManifest(dest, repo string) (*downloadManifest, bool) {
	return readDownloadManifestFor(dest, "", repo)
}

// readDownloadManifestFor matches an optional source as well as repo. Legacy
// manifests without a source field remain accepted.
func readDownloadManifestFor(dest, source, repo string) (*downloadManifest, bool) {
	m, ok := readRawDownloadManifest(dest)
	if !ok {
		return nil, false
	}
	if strings.TrimSpace(m.Repo) != strings.TrimSpace(repo) {
		return nil, false
	}
	if strings.TrimSpace(source) != "" && strings.TrimSpace(m.Source) != "" &&
		!strings.EqualFold(strings.TrimSpace(m.Source), strings.TrimSpace(source)) {
		return nil, false
	}
	return m, true
}

func writeDownloadManifest(dest, repo, rev string, files []remoteFile) error {
	return writeDownloadManifestFor(dest, "", repo, rev, files)
}

func writeDownloadManifestFor(dest, source, repo, rev string, files []remoteFile) error {
	m := downloadManifest{Source: source, Repo: repo, Revision: rev}
	for _, f := range files {
		m.Files = append(m.Files, manifestFileMeta{Path: f.Path, Size: f.Size, SHA256: f.SHA256})
	}
	blob, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return errs.Wrap("create "+dest, err)
	}
	tmp, err := os.CreateTemp(dest, downloadManifestName+".tmp-")
	if err != nil {
		return errs.Wrap("write "+downloadManifestName, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(append(blob, '\n')); err != nil {
		tmp.Close()
		return errs.Wrap("write "+tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return errs.Wrap("write "+tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return errs.Wrap("write "+tmpName, err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return errs.Wrap("write "+tmpName, err)
	}
	if err := os.Rename(tmpName, downloadManifestPath(dest)); err != nil {
		return errs.Wrap("write "+downloadManifestPath(dest), err)
	}
	return nil
}

func manifestFiles(m *downloadManifest) []remoteFile {
	out := make([]remoteFile, 0, len(m.Files))
	for _, f := range m.Files {
		out = append(out, remoteFile{Path: f.Path, Size: f.Size, SHA256: f.SHA256})
	}
	return out
}

// manifestMissing returns expected files that are absent, empty, or whose size
// does not match the recorded remote size (size>0). This is the host-level
// completeness check: a partial download is never "complete".
func manifestMissing(dest string, files []remoteFile) []remoteFile {
	var missing []remoteFile
	for _, f := range files {
		target := filepath.Join(dest, filepath.FromSlash(f.Path))
		info, err := os.Stat(target)
		if err != nil || info.IsDir() || (f.Size > 0 && info.Size() != f.Size) {
			missing = append(missing, f)
		}
	}
	return missing
}

// cleanupMismatchedDownload removes files and partial artifacts that do not
// match the freshly listed source file set. Matching completed files stay so
// a resumed/re-listed download does not re-fetch unchanged bytes.
func cleanupMismatchedDownload(dest, source, repo string, old *downloadManifest, selected []remoteFile) {
	expected := make(map[string]int64, len(selected))
	for _, f := range selected {
		expected[f.Path] = f.Size
	}
	if old != nil {
		sourceMismatch := (strings.TrimSpace(old.Source) != "" &&
			strings.TrimSpace(source) != "" &&
			!strings.EqualFold(strings.TrimSpace(old.Source), strings.TrimSpace(source))) ||
			(strings.TrimSpace(old.Repo) != "" &&
				strings.TrimSpace(repo) != "" &&
				strings.TrimSpace(old.Repo) != strings.TrimSpace(repo))
		for _, f := range old.Files {
			size, ok := expected[f.Path]
			if !sourceMismatch && ok && f.Size == size {
				continue
			}
			removeWeightFileArtifacts(dest, f.Path)
		}
	}
	cleanupStalePartialArtifacts(dest, expected)
}

func removeWeightFileArtifacts(dest, relPath string) {
	target := filepath.Join(dest, filepath.FromSlash(relPath))
	_ = os.Remove(target)
	_ = os.Remove(target + ".incomplete")
	clearAcceleratorState(target)
	parts, _ := filepath.Glob(target + ".incomplete.part*")
	for _, part := range parts {
		_ = os.Remove(part)
	}
}

func cleanupStalePartialArtifacts(dest string, expected map[string]int64) {
	_ = filepath.WalkDir(dest, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if suffix := ".incomplete.m314dl"; strings.HasSuffix(name, suffix) && name != suffix {
				base := strings.TrimSuffix(name, suffix)
				target := filepath.Join(filepath.Dir(path), base)
				rel, relErr := filepath.Rel(dest, target)
				if relErr == nil {
					if _, ok := expected[filepath.ToSlash(rel)]; !ok {
						_ = os.RemoveAll(path)
						return filepath.SkipDir
					}
				}
			}
			return nil
		}
		if name == incompleteMarker || name == downloadManifestName || name == ".flashcli_model.json" {
			return nil
		}
		relSelf, selfErr := filepath.Rel(dest, path)
		if selfErr == nil {
			if _, ok := expected[filepath.ToSlash(relSelf)]; ok {
				// A legitimate remote filename may itself contain ".incomplete".
				return nil
			}
		}
		parent := filepath.Dir(path)
		matched := false
		for pos := 0; pos < len(name); {
			idxRel := strings.Index(name[pos:], ".incomplete")
			if idxRel < 0 {
				break
			}
			idx := pos + idxRel
			if idx > 0 {
				targetPath := filepath.Join(parent, name[:idx])
				if rel, relErr := filepath.Rel(dest, targetPath); relErr == nil {
					if _, ok := expected[filepath.ToSlash(rel)]; ok {
						matched = true
						break
					}
				}
			}
			pos = idx + 1
		}
		if !matched {
			_ = os.Remove(path)
		}
		return nil
	})
}
