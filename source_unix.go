//go:build !windows

package main

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// runCommand runs cmd in a session of its own, so that canceling it kills all
// it started, not only sh. A background process group in this session would
// allow that too, but an ssh that prompts on the terminal from there is
// stopped until the timeout; without a terminal it fails at once.
func runCommand(cmd *exec.Cmd) error {
	cmd.SysProcAttr = detached()
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	// Ctrl-C does not reach the new session either.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(sigs)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case sig := <-sigs:
		_ = cmd.Cancel()
		signal.Reset(sig)
		_ = syscall.Kill(os.Getpid(), sig.(syscall.Signal))
		return <-done
	}
}
