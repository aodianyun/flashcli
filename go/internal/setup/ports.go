package setup

import (
	"fmt"
	"net"
	"strings"
)

// loopbackFallbackPorts mirrors the Windows installer's candidate list: when
// the requested loopback port is taken, try these in order.
var loopbackFallbackPorts = []string{"18790", "28790", "38790", "48790"}

// selectLoopbackAddr returns a bindable loopback address, starting with the
// requested one. Non-loopback hosts are returned unchanged (the caller owns
// reachability there).
func selectLoopbackAddr(requested string, fallbacks []string) (string, error) {
	host, port, err := net.SplitHostPort(requested)
	if err != nil {
		host, port = "127.0.0.1", "8790"
	}
	if host != "" && host != "127.0.0.1" && host != "localhost" {
		return requested, nil
	}
	candidates := []string{port}
	for _, p := range fallbacks {
		if p != port {
			candidates = append(candidates, p)
		}
	}
	for _, p := range candidates {
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", p))
		if err == nil {
			_ = ln.Close()
			return net.JoinHostPort("127.0.0.1", p), nil
		}
	}
	return "", fmt.Errorf("no free local API port (tried %s)", strings.Join(candidates, ", "))
}
