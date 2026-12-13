//go:build !windows

package main

import "syscall"

// A new session keeps the refresh out of the process group that a status
// line host kills when it gives up on the command.
func detached() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
