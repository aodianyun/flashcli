package host

import (
	"sync"
	"time"
)

// Bundle metadata (serve capabilities) and runtime directory sizes are
// disk-derived and only change when a pull, unload, or clean rewrites the
// cache. Caching them makes ListModels cheap enough for the WebSocket to send
// model states on every tick instead of once per 30 s.
const metadataCacheTTL = time.Minute

type capabilitiesEntry struct {
	values []string
	at     time.Time
}

type sizeEntry struct {
	bytes int64
	at    time.Time
}

var (
	metadataMu         sync.Mutex
	cachedCapabilities = map[string]capabilitiesEntry{}
	cachedRuntimeSizes = map[string]sizeEntry{}
)

// InvalidateCaches drops the disk-derived metadata cache. Cache mutations
// (pull, remove, clean) call it so the next model snapshot is exact.
func InvalidateCaches() {
	metadataMu.Lock()
	cachedCapabilities = map[string]capabilitiesEntry{}
	cachedRuntimeSizes = map[string]sizeEntry{}
	metadataMu.Unlock()
}

func cachedCapabilitiesFor(root string) ([]string, bool) {
	metadataMu.Lock()
	defer metadataMu.Unlock()
	entry, ok := cachedCapabilities[root]
	if !ok || time.Since(entry.at) >= metadataCacheTTL {
		return nil, false
	}
	return append([]string(nil), entry.values...), true
}

func storeCapabilities(root string, values []string) {
	metadataMu.Lock()
	cachedCapabilities[root] = capabilitiesEntry{
		values: append([]string(nil), values...),
		at:     time.Now(),
	}
	metadataMu.Unlock()
}

func cachedRuntimeSizeFor(id string) (int64, bool) {
	metadataMu.Lock()
	defer metadataMu.Unlock()
	entry, ok := cachedRuntimeSizes[id]
	if !ok || time.Since(entry.at) >= metadataCacheTTL {
		return 0, false
	}
	return entry.bytes, true
}

func storeRuntimeSize(id string, bytes int64) {
	metadataMu.Lock()
	cachedRuntimeSizes[id] = sizeEntry{bytes: bytes, at: time.Now()}
	metadataMu.Unlock()
}
