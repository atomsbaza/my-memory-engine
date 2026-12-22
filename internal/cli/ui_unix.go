//go:build !windows

package cli

import (
	"os/signal"
	"syscall"
)

// ignoreTTYInput keeps `mem ui &` running: a background job that reads its
// terminal is otherwise stopped. With the signal ignored the read fails and
// only the Enter-for-a-new-link listener ends.
func ignoreTTYInput() { signal.Ignore(syscall.SIGTTIN) }
