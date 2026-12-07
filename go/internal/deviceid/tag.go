// Package deviceid derives the opaque device tag shared by the model alias
// cache and the host cache cleanup.
package deviceid

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Tag hashes a device id. The raw id is never persisted in the alias cache or
// a cache marker.
func Tag(deviceID string) string {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(deviceID))
	return hex.EncodeToString(sum[:8])
}
