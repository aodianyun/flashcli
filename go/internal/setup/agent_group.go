package setup

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"regexp"
	"strings"
)

// groupNameRE is the subset of POSIX group names used by the Agent control
// file. It is validated before the name reaches a unit file or groupadd.
var groupNameRE = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// lookupGroup and createGroup are variables so tests never touch the host's
// real group database.
var (
	lookupGroup = user.LookupGroup
	createGroup = func(name string) error {
		return exec.Command("groupadd", "--system", name).Run()
	}
)

// ensureAgentGroup creates the group that owns the control endpoint file. The
// Agent refuses to start when --control-file-group names a missing group, so
// this must run before the unit is enabled.
func ensureAgentGroup(opts Options) error {
	group := strings.TrimSpace(opts.AgentControlFileGroup)
	if group == "" {
		return nil
	}
	if !groupNameRE.MatchString(group) {
		return fmt.Errorf("invalid --agent-control-file-group %q; use a lowercase POSIX group name", group)
	}
	if _, err := lookupGroup(group); err == nil {
		return nil
	}
	if opts.DryRun {
		return nil
	}
	if err := createGroup(group); err != nil {
		return fmt.Errorf("create group %q for the agent control file: %w", group, err)
	}
	return nil
}

// addInvokingUserToAgentGroup makes the sudo caller a member so the desktop can
// read the 0640 control file. Group membership only applies to new sessions;
// setup prints that a re-login is required.
func addInvokingUserToAgentGroup(opts Options) {
	group := strings.TrimSpace(opts.AgentControlFileGroup)
	userName := strings.TrimSpace(os.Getenv("SUDO_USER"))
	if group == "" || userName == "" || userName == "root" {
		return
	}
	if _, err := user.Lookup(userName); err != nil {
		return
	}
	_ = exec.Command("usermod", "-aG", group, userName).Run()
}
