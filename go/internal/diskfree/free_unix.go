//go:build linux || darwin

package diskfree

import "syscall"

func free(path string) (int64, error) {
	s, err := space(path)
	return s.Free, err
}

func space(path string) (Space, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return Space{}, err
	}
	// Bavail is "free to unprivileged users"; Bsize is the block size.
	total := int64(st.Blocks) * int64(st.Bsize)
	free := int64(st.Bavail) * int64(st.Bsize)
	used := total - free
	if used < 0 {
		used = 0
	}
	return Space{Total: total, Used: used, Free: free}, nil
}
