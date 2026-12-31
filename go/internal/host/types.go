package host

// PullEvent describes a pull phase for CLI/server progress sinks. The
// byte/file fields mirror progress.Update; TotalBytes is 0 when the expected
// size is unknown (callers must not invent a percentage in that case).
type PullEvent struct {
	Phase          string  `json:"phase"`
	Message        string  `json:"message,omitempty"`
	Ref            string  `json:"ref"`
	CompletedBytes int64   `json:"completed_bytes,omitempty"`
	TotalBytes     int64   `json:"total_bytes,omitempty"`
	FilesDone      int     `json:"files_done,omitempty"`
	FilesTotal     int     `json:"files_total,omitempty"`
	SpeedBPS       float64 `json:"speed_bps,omitempty"`
	Source         string  `json:"source,omitempty"`
}

// PullOptions controls a pull operation.
type PullOptions struct {
	Quiet         bool
	NoAutoInstall bool
	// VerifyWeights re-lists the remote weights even when the local download
	// manifest is complete (explicit `flashcli pull`). App installs leave it
	// false so an already cached model is used without touching the network.
	VerifyWeights bool
	// Force re-downloads the bundle tree/manifest even when the cache marker is
	// present (model-page 重新同步 for an in-place content refresh).
	Force bool
	// ModelID is the external FlashHub model id that resolved to this bundle.
	// It is recorded in the cache marker for /api/v1/models; it is never a
	// bundle ref.
	ModelID string
	// ModelName/ModelVersion are the resolved external identity. The cache
	// mapping is (ModelName, ModelVersion, DeviceTag) -> bundle ref.
	ModelName    string
	ModelVersion string
	// DeviceTag scopes the mapping to the device that resolved it. It is a hash,
	// never the device id.
	DeviceTag string
	// Replace removes other cached refs for the same identity after this pull
	// succeeds. It is used by resync and app prepare; Busy prevents replacing a
	// ref that is still loaded. OldRefs are the identity's cached refs, computed
	// by the caller with modelview (the host does not resolve model ids).
	Replace  bool
	OldRefs  []string
	Busy     func(ref string) bool
	Progress func(PullEvent)
}

// PullResult is the materialized bundle/checkpoint after a successful pull.
type PullResult struct {
	BundleRoot string
	Version    string
	Variant    string
	Checkpoint string
}
