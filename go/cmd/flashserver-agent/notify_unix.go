//go:build unix

package main

import (
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// notifySystemd sends one sd_notify datagram. It is a no-op when the process
// was not started by systemd (NOTIFY_SOCKET unset), which is the case for a
// manual run and for the Windows agent.
func notifySystemd(state string) error {
	addr := os.Getenv("NOTIFY_SOCKET")
	if addr == "" {
		return nil
	}
	// Abstract namespace sockets are encoded as "@name" in NOTIFY_SOCKET.
	if strings.HasPrefix(addr, "@") {
		addr = "\x00" + addr[1:]
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: addr, Net: "unixgram"})
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Write([]byte(state))
	return err
}

func notifyReady() error {
	return notifySystemd("READY=1\nSTATUS=flashserver agent ready\n")
}

// watchdogInterval returns how often WATCHDOG=1 must be sent. systemd gives the
// deadline in WATCHDOG_USEC; send at one third so one missed tick is harmless.
// A zero duration means the unit has no watchdog.
func watchdogInterval() time.Duration {
	raw := strings.TrimSpace(os.Getenv("WATCHDOG_USEC"))
	if raw == "" {
		return 0
	}
	usec, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || usec <= 0 {
		return 0
	}
	interval := time.Duration(usec) * time.Microsecond / 3
	if interval < time.Second {
		interval = time.Second
	}
	return interval
}
