//go:build !windows

// Package winjob wraps Windows Job Objects for process-tree ownership. It is a
// no-op placeholder on other platforms, which use process groups instead.
package winjob

import "errors"

// Job is unavailable outside Windows.
type Job struct{}

// New reports that Windows Job Objects are unavailable.
func New(bool) (*Job, error) {
	return nil, errors.New("Windows Job Objects are only available on Windows")
}

func (*Job) Assign(int) error { return errors.New("unsupported") }
func (*Job) Terminate() error { return nil }
func (*Job) Close() error     { return nil }
