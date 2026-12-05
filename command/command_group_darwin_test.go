package command

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestCommandDarwinGroupSignalFailures(t *testing.T) {
	const leader = 100
	process := func(pid int32, state int8) unix.KinfoProc {
		var p unix.KinfoProc
		p.Proc.P_pid, p.Proc.P_stat = pid, state
		return p
	}
	probeErr := errors.New("process inventory unavailable")
	for _, tc := range []struct {
		name      string
		members   []unix.KinfoProc
		probeErr  error
		wantError error
	}{
		{name: "zombie leader only", members: []unix.KinfoProc{process(leader, 5)}},
		{name: "zombie group", members: []unix.KinfoProc{process(leader, 5), process(101, 5)}},
		{name: "live descendant", members: []unix.KinfoProc{process(leader, 5), process(101, 3)}, wantError: syscall.EPERM},
		{name: "live leader", members: []unix.KinfoProc{process(leader, 2)}, wantError: syscall.EPERM},
		{name: "leader missing", members: []unix.KinfoProc{process(101, 5)}, wantError: syscall.EPERM},
		{name: "empty inventory", wantError: syscall.EPERM},
		{name: "inventory fails", probeErr: probeErr, wantError: probeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := resolveDarwinGroupSignal(leader, syscall.EPERM, func(pid int) ([]unix.KinfoProc, error) {
				if pid != leader {
					t.Fatalf("inventory pid=%d, want %d", pid, leader)
				}
				return tc.members, tc.probeErr
			}, func() bool { return false })
			if !errors.Is(err, tc.wantError) {
				t.Fatalf("group cleanup error = %v, want %v", err, tc.wantError)
			}
		})
	}
}

func TestCommandDarwinGroupWaitsForExitingDescendant(t *testing.T) {
	const leader = 100
	var parent, child unix.KinfoProc
	parent.Proc.P_pid, parent.Proc.P_stat = leader, 5
	child.Proc.P_pid, child.Proc.P_stat = 101, 3
	checks := 0
	err := resolveDarwinGroupSignal(leader, syscall.EPERM, func(int) ([]unix.KinfoProc, error) {
		checks++
		if checks == 2 {
			child.Proc.P_stat = 5
		}
		return []unix.KinfoProc{parent, child}, nil
	}, func() bool { return checks < 2 })
	if err != nil || checks != 2 {
		t.Fatalf("cleanup error = %v, inventory checks = %d", err, checks)
	}
}

func TestCommandDarwinGroupReportsPersistentLiveDescendant(t *testing.T) {
	const leader = 100
	var parent, child unix.KinfoProc
	parent.Proc.P_pid, parent.Proc.P_stat = leader, 5
	child.Proc.P_pid, child.Proc.P_stat = 101, 3
	checks := 0
	err := resolveDarwinGroupSignal(leader, syscall.EPERM, func(int) ([]unix.KinfoProc, error) {
		checks++
		return []unix.KinfoProc{parent, child}, nil
	}, func() bool { return checks < 3 })
	if !errors.Is(err, syscall.EPERM) || !strings.Contains(err.Error(), "101:3") || checks != 3 {
		t.Fatalf("cleanup error = %v, inventory checks = %d", err, checks)
	}
}

func TestCommandDarwinProcessGroupInventory(t *testing.T) {
	t.Setenv("JIG_COMMAND_HELPER", "sleep")
	t.Setenv("JIG_COMMAND_DELAY_MS", "30000")
	cmd := exec.Command(os.Args[0], "-test.run=^TestCommandProcessHelper$")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	pid := cmd.Process.Pid
	list := func(pid int) ([]unix.KinfoProc, error) {
		return unix.SysctlKinfoProcSlice("kern.proc.pgrp", pid)
	}
	checkLeader := func(zombie bool) {
		t.Helper()
		processes, err := list(pid)
		if err != nil {
			t.Fatalf("inspect process group: %v", err)
		}
		for _, process := range processes {
			if int(process.Proc.P_pid) == pid {
				if (process.Proc.P_stat == 5) != zombie {
					t.Fatalf("leader status = %d, zombie wanted %v", process.Proc.P_stat, zombie)
				}
				return
			}
		}
		t.Fatalf("leader %d missing from process group", pid)
	}
	checkLeader(false)
	if err := resolveDarwinGroupSignal(pid, syscall.EPERM, list, func() bool { return false }); !errors.Is(err, syscall.EPERM) {
		t.Fatalf("live group permission error = %v", err)
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		exited, err := commandLeaderExited(pid)
		if err != nil {
			t.Fatal(err)
		}
		if exited {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("command did not terminate")
		}
		time.Sleep(time.Millisecond)
	}
	checkLeader(true)
	if err := resolveDarwinGroupSignal(pid, syscall.EPERM, list, func() bool { return false }); err != nil {
		t.Fatalf("zombie-only group: %v", err)
	}
	if err := killCommandGroup(pid); err != nil {
		t.Fatalf("clean zombie-only group: %v", err)
	}
}
