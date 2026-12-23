// Package inferexec builds the argv/env for the bundle infer process and
// re-execs into it.
package inferexec

import (
	"runtime"
	"strings"

	"github.com/aodianyun/flashcli/go/internal/paths"
)

// BuildArgv returns the infer command:
//
//	<python> -m flashcli_bundle.infer <capability> <rest...>
func BuildArgv(python, capability string, rest []string) []string {
	argv := make([]string, 0, 3+len(rest))
	argv = append(argv, python, "-m", "flashcli_bundle.infer", capability)
	argv = append(argv, rest...)
	return argv
}

// BuildEnv returns env with the infer-process overrides applied. Keys the host
// sets per launch (including FLASHCLI_STARTUP_T0_MS, appended by the caller)
// are stripped so a value inherited from a parent process never shadows them.
func BuildEnv(base []string, runtimeID, bundleRoot, venvRoot string) []string {
	env := make([]string, 0, len(base)+8)
	for _, kv := range base {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if isStrippedEnvKey(key) {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"HF_HUB_OFFLINE=1",
		"TRANSFORMERS_OFFLINE=1",
		"HF_DATASETS_OFFLINE=1",
		"FLASHCLI_IN_BUNDLE_VENV=1",
		"FLASHCLI_HOME="+paths.Home(),
		"FLASHCLI_RUNTIME_ID="+runtimeID,
		"FLASHCLI_BUNDLE_ROOT="+bundleRoot,
		"VIRTUAL_ENV="+venvRoot,
	)
	return env
}

// strippedEnvKeys are per-launch values the host owns. Windows environment
// variable names are case-insensitive, so comparison uses EqualFold there.
var strippedEnvKeys = map[string]bool{
	"PYTHONPATH":                    true,
	"PYTHONSAFEPATH":                true,
	"PYTHONHOME":                    true,
	"PYTHONSTARTUP":                 true,
	"PYTHONUSERBASE":                true,
	"HF_HUB_OFFLINE":                true,
	"TRANSFORMERS_OFFLINE":          true,
	"HF_DATASETS_OFFLINE":           true,
	"FLASHCLI_IN_BUNDLE_VENV":       true,
	"FLASHCLI_RUNTIME_ID":           true,
	"FLASHCLI_RUNTIME_ENV_KEY":      true,
	"FLASHCLI_RUNTIME_CUDA_TAG":     true,
	"FLASHCLI_HOME":                 true,
	"FLASHCLI_BUNDLE_ROOT":          true,
	"FLASHCLI_STARTUP_T0_MS":        true,
	"VIRTUAL_ENV":                   true,
	"FLASHCLI_CACHE_DIR":            true,
	"FLASHCLI_CACHE_CAPACITY_BYTES": true,
}

func isStrippedEnvKey(key string) bool { return isStrippedEnvKeyFor(runtime.GOOS, key) }

func isStrippedEnvKeyFor(goos, key string) bool {
	if goos == "windows" {
		for k := range strippedEnvKeys {
			if strings.EqualFold(key, k) {
				return true
			}
		}
		return false
	}
	return strippedEnvKeys[key]
}
