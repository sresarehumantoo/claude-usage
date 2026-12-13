//go:build !windows

package usage

import (
	"fmt"
	"os"
	"syscall"
)

// nonblock keeps opening a FIFO planted at a cache path from blocking, so
// that openFile can refuse it.
const nonblock = syscall.O_NONBLOCK

func checkOwner(dir string, fi os.FileInfo) error {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || int64(st.Uid) != int64(os.Getuid()) {
		return fmt.Errorf("%s is not owned by the current user", dir)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is writable by other users", dir)
	}
	return nil
}
