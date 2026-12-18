package runtimecontrol

// NativeAdapterOptions configures the native (non-WSL) Windows runtime
// adapter. The Agent owns a single per-user flashserver process and stores its
// pid/log/autostart marker under StateDir.
type NativeAdapterOptions struct {
	Service        string
	FlashserverBin string
	ConfigPath     string
	StateDir       string
	Home           string
	LogPath        string
}
