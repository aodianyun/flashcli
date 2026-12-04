//go:build linux || darwin

package diskfree

import "syscall"

func free(path string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	// Bavail is "free to unprivileged users"; Bsize is the block size.
	return int64(st.Bavail) * int64(st.Bsize), nil
}
