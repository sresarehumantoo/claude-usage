//go:build !windows

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// waitingSource leaves the PID of its child in pid.
const waitingSource = `sleep 30 & echo $! >"$CU_TEST_DIR/pid"; wait`

func childPID(t *testing.T, dir string) int {
	t.Helper()
	for range 100 {
		b, _ := os.ReadFile(filepath.Join(dir, "pid"))
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
			return pid
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the source command did not start its child")
	return 0
}

func expectGone(t *testing.T, pid int) {
	t.Helper()
	for range 100 {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("the source command's child was left running")
}

func TestRunSourceTimeoutKillsChildren(t *testing.T) {
	dir := sourceEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, err := runSource(ctx, waitingSource, ""); err == nil {
		t.Error("no error after a timeout")
	}
	expectGone(t, childPID(t, dir))
}

func TestRunSourceSuccessKeepsChildren(t *testing.T) {
	dir := sourceEnv(t)
	if _, err := runSource(context.Background(), `sleep 30 >/dev/null 2>&1 & echo $! >"$CU_TEST_DIR/pid"`, ""); err != nil {
		t.Fatal(err)
	}
	pid := childPID(t, dir)
	if err := syscall.Kill(pid, 0); err != nil {
		t.Errorf("the source command's child is gone: %v", err)
	}
	// In the terminal's session, a prompt from the background would hang.
	own, _ := unix.Getsid(0)
	if sid, err := unix.Getsid(pid); err != nil || sid == own {
		t.Errorf("the source command ran in session %d (%v), want one of its own", sid, err)
	}
}

func TestRunSourceInterrupt(t *testing.T) {
	if os.Getenv("CU_TEST_INTERRUPT") != "" {
		var out, errOut bytes.Buffer
		run([]string{"--source-command", waitingSource}, &out, &errOut)
		return
	}
	dir := sourceEnv(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunSourceInterrupt$")
	cmd.Env = append(os.Environ(), "CU_TEST_INTERRUPT=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := childPID(t, dir)
	cmd.Process.Signal(os.Interrupt)
	cmd.Wait()
	if ws := cmd.ProcessState.Sys().(syscall.WaitStatus); ws.Signal() != syscall.SIGINT {
		t.Errorf("ended with %v, want death by SIGINT", cmd.ProcessState)
	}
	expectGone(t, pid)
}
