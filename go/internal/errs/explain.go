package errs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
)

// Hint returns a short, actionable remedy for a low-level failure, or "" when
// the cause is not recognized. The original error text already names the
// errno/status; the hint tells the user what to do next.
func Hint(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out; check the network or proxy and retry"
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return "free disk space or point FLASHCLI_HOME at another disk"
	case errors.Is(err, syscall.EROFS):
		return "the target is on a read-only filesystem"
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return "check permissions and ownership of the target directory"
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE):
		return "too many open files; raise the limit or restart"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return "network unreachable; check the connection"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused; check the network or proxy"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE),
		errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return "connection interrupted; retry or switch mirror"
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "DNS lookup failed; check the network or enable domestic mirrors"
	}
	var nerr net.Error
	if errors.As(err, &nerr) && nerr.Timeout() {
		return "network timeout; check the connection or retry"
	}
	return ""
}

// Wrap prefixes err with the operation and appends the remedy for recognized
// causes. It keeps the error chain, so errors.Is/As still work.
func Wrap(op string, err error) error {
	if err == nil {
		return nil
	}
	if hint := Hint(err); hint != "" {
		return fmt.Errorf("%s: %w (%s)", op, err, hint)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// HTTPHint describes what to do about a non-2xx response.
func HTTPHint(code int) string {
	switch code {
	case 401:
		return "authentication required; provide a token"
	case 403:
		return "access denied; the repository may be private or rate-limited"
	case 404:
		return "not found; check the repo, revision, or mirror"
	case 408:
		return "request timeout; retry"
	case 416:
		return "resume range rejected; delete the .incomplete file and retry"
	case 429:
		return "rate limited; wait or use a mirror/token"
	}
	if code >= 500 {
		return "server error; retry later or use a mirror"
	}
	return ""
}
