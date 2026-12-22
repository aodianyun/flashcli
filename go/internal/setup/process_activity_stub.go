//go:build !windows

package setup

import "errors"

func processCreatedTime(int) int64 { return 0 }

func inspectProcessInstanceActivity(int, int64) (processActivityState, error) {
	return processActivityUnknown, errors.New("Windows process activity is only available on Windows")
}
