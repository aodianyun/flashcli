//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/user"
	"strconv"
)

// chownGroup sets the endpoint file's group so a host application group can
// read it without world-readable permissions.
func chownGroup(path, group string) error {
	g, err := user.LookupGroup(group)
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return fmt.Errorf("group %s: %w", group, err)
	}
	return os.Chown(path, -1, gid)
}
