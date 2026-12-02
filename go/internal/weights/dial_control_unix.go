//go:build linux || darwin

package weights

import (
	"net"
	"syscall"
	"time"
)

// downloadDialControl raises the socket buffers for large ranged downloads.
// The kernel caps these at net.core.{r,w}mem_max, so a failed setsockopt is
// harmless.
func downloadDialControl(_, _ string, c syscall.RawConn) error {
	return c.Control(func(fd uintptr) {
		_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, 4<<20)
		_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF, 4<<20)
	})
}

func newDownloadDialer() *net.Dialer {
	return &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: downloadDialControl}
}
