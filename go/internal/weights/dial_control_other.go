//go:build !linux && !darwin

package weights

import (
	"net"
	"time"
)

// newDownloadDialer uses the platform default socket buffers (Windows has no
// portable SO_RCVBUF equivalent through the stdlib syscall package).
func newDownloadDialer() *net.Dialer {
	return &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
}
