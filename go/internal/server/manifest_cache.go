package server

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/host"
	"github.com/aodianyun/flashcli/go/internal/manifest"
	"github.com/aodianyun/flashcli/go/internal/preflight"
	"github.com/aodianyun/flashcli/go/internal/ref"
	"github.com/aodianyun/flashcli/go/internal/serveopts"
)

const (
	defaultGpuStaticTTL      = 30 * time.Second
	remoteManifestCacheTTL   = 30 * time.Second
	localBundleInfoCacheSize = 512
)

type bundleInfoCacheEntry struct {
	info     BundleInfo
	variant  string
	envSig   string
	hasFile  bool
	filePath string
	fileSize int64
	fileMod  int64
	expires  time.Time
}

type bundleInfoMeta struct {
	variant  string
	hasFile  bool
	filePath string
	fileSize int64
	fileMod  int64
}

func (s *Server) invalidateBundleInfoCache(refStr string) {
	if s == nil {
		return
	}
	s.inspectMu.Lock()
	if s.inspectCache != nil {
		if strings.TrimSpace(refStr) == "" {
			s.inspectCache = map[string]bundleInfoCacheEntry{}
		} else {
			delete(s.inspectCache, refStr)
		}
	}
	s.inspectMu.Unlock()
}

func (s *Server) gpuStaticInfo() *preflight.GpuInfo {
	if s == nil {
		return preflight.DetectGPU()
	}
	ttl := defaultGpuStaticTTL
	if s.gpuStaticTTL > 0 {
		ttl = s.gpuStaticTTL
	}
	s.gpuStaticMu.Lock()
	if !s.gpuStaticAt.IsZero() && time.Since(s.gpuStaticAt) < ttl {
		info := s.gpuStaticInfoCache
		s.gpuStaticMu.Unlock()
		return info
	}
	s.gpuStaticMu.Unlock()

	probe := s.gpuStaticProbe
	if probe == nil {
		probe = preflight.DetectGPU
	}
	info := probe()
	s.gpuStaticMu.Lock()
	s.gpuStaticInfoCache = info
	s.gpuStaticAt = time.Now()
	s.gpuStaticMu.Unlock()
	return info
}

func gpuInfoSignature(info *preflight.GpuInfo) string {
	if info == nil {
		return ""
	}
	return strings.Join([]string{
		info.Vendor, info.Kind, info.Accel, info.RuntimeTag, info.CudaTag,
		info.SM, info.Driver, info.GPUName, info.OSName, info.Arch,
	}, "|")
}

// inspectBundleCached returns the parsed admission metadata for refStr,
// revalidating local manifest files by stat and reusing parsed results while
// the selected GPU static environment is unchanged. Uncached FlashHub manifest
// fetches use a short TTL because BundleManifest returns them from a temporary
// directory.
func (s *Server) inspectBundleCached(refStr string) (BundleInfo, error) {
	_, variant, err := ref.SplitVariant(refStr)
	if err != nil {
		return BundleInfo{}, err
	}
	envSig := gpuInfoSignature(s.gpuStaticInfo())
	now := time.Now()

	s.inspectMu.Lock()
	if ent, ok := s.inspectCache[refStr]; ok && ent.variant == variant && ent.envSig == envSig {
		if ent.hasFile {
			if fi, err := os.Stat(ent.filePath); err == nil &&
				fi.Size() == ent.fileSize && fi.ModTime().UnixNano() == ent.fileMod {
				s.inspectMu.Unlock()
				return ent.info, nil
			}
		} else if now.Before(ent.expires) {
			s.inspectMu.Unlock()
			return ent.info, nil
		}
	}
	s.inspectMu.Unlock()

	info, meta, err := loadBundleInfo(refStr)
	if err != nil {
		return BundleInfo{}, err
	}
	entry := bundleInfoCacheEntry{
		info: info, variant: meta.variant, envSig: envSig,
		hasFile: meta.hasFile, filePath: meta.filePath,
		fileSize: meta.fileSize, fileMod: meta.fileMod,
		expires: now.Add(remoteManifestCacheTTL),
	}
	s.inspectMu.Lock()
	if s.inspectCache == nil {
		s.inspectCache = map[string]bundleInfoCacheEntry{}
	}
	if len(s.inspectCache) >= localBundleInfoCacheSize {
		// Keep the cache bounded for long-lived daemons; stale entries are
		// revalidated by stat/TTL on the next lookup anyway.
		s.inspectCache = map[string]bundleInfoCacheEntry{}
	}
	s.inspectCache[refStr] = entry
	s.inspectMu.Unlock()
	return info, nil
}

func loadBundleInfo(refStr string) (BundleInfo, bundleInfoMeta, error) {
	_, variant, err := ref.SplitVariant(refStr)
	if err != nil {
		return BundleInfo{}, bundleInfoMeta{}, err
	}
	m, root, err := host.BundleManifest(refStr)
	if err != nil {
		return BundleInfo{}, bundleInfoMeta{}, err
	}
	if _, err := manifest.ResolveVariant(m, variant); err != nil {
		return BundleInfo{}, bundleInfoMeta{}, err
	}
	m, err = host.ApplyEnv(m)
	if err != nil {
		return BundleInfo{}, bundleInfoMeta{}, err
	}
	resourceNeeds := m.Resources()
	serveSpec := m.EntryFor("serve", variant)
	meta := bundleInfoMeta{variant: variant}
	path := filepath.Join(root, manifest.Filename)
	if fi, statErr := os.Stat(path); statErr == nil && !fi.IsDir() {
		meta.hasFile = true
		meta.filePath = path
		meta.fileSize = fi.Size()
		meta.fileMod = fi.ModTime().UnixNano()
	}
	return BundleInfo{
		Name:         m.Name,
		RunOnly:      serveSpec == nil,
		EngineServe:  serveSpec != nil && serveSpec.Kind == "python" && serveSpec.Mode == "engine",
		MinVRAMMiB:   resourceNeeds.MinVRAMMiB,
		MinRAMMiB:    resourceNeeds.MinRAMMiB,
		GPUCount:     resourceNeeds.GPUCount,
		ServeOptions: serveopts.FromManifest(m, variant),
		Capabilities: m.ServeCapabilities(),
		Manifest:     m,
	}, meta, nil
}
