package ownprobe

import (
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The script leaves processes behind on purpose: "start" puts the supervisor in the background, "stop" only signals it and its
// worker, and a worker that ends on a signal does not wait for the curls of the cycle it was in. A test can wait for the pids the
// pid files name, but not for those: the workers of earlier starts, their curls, a sleep. One of them still wrote
// fake/calls while the directory of the test was being removed ("TempDir RemoveAll cleanup: directory not empty").
//
// So every process a lab starts joins one process group and inherits the write end of one pipe, and so does everything it
// forks. When the test ends the group is killed, and the read end reports the end of the file once the last of them has closed
// its copy, which is when it is gone. This is registered after the temporary directory of the test, so it runs before the removal.
func (l *lab) startGroup() {
	l.t.Helper()
	r, w, err := os.Pipe()
	must(l.t, err)
	// The leader does nothing; it lives as long as the lab, so that the number of the group cannot go to a stranger's process.
	leader := exec.Command("cat")
	leader.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	_, err = leader.StdinPipe()
	must(l.t, err)
	must(l.t, startCmd(leader))
	l.group, l.hold = leader.Process.Pid, w
	l.t.Cleanup(func() {
		_ = syscall.Kill(-l.group, syscall.SIGKILL)
		_ = leader.Wait()
		_ = w.Close()
		// The deadline only turns a process that left the group (none does) into a failure with a name instead of a hung run.
		_ = r.SetReadDeadline(time.Now().Add(time.Minute))
		if _, err := r.Read(make([]byte, 1)); err != io.EOF {
			l.t.Errorf("a process of the lab outlived the kill of its group: %v", err)
		}
		_ = r.Close()
	})
}

// own makes c, and what c leaves behind, a process the lab ends with the test. Every start of the script or of a shell in a
// lab goes through it.
func (l *lab) own(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: l.group}
	c.ExtraFiles = []*os.File{l.hold}
}

// waitGroupGone waits until no process of the lab's group lives but its leader: what the lab started and what those left behind,
// the ones started meanwhile included. False when one still lives after 30 s.
func (l *lab) waitGroupGone() bool {
	deadline := time.Now().Add(30 * time.Second)
	for left := l.groupPids(); len(left) > 0; left = l.groupPids() {
		for _, p := range left {
			for l.inGroup(p) {
				if time.Now().After(deadline) {
					return false
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
	}
	return true
}

// leftovers are the command lines of the lab's processes that live now, for the message of a test that fails on them.
func (l *lab) leftovers() []string {
	var out []string
	for _, p := range l.groupPids() {
		raw, _ := os.ReadFile("/proc/" + strconv.Itoa(p) + "/cmdline")
		out = append(out, strings.TrimSpace(strings.ReplaceAll(string(raw), "\x00", " ")))
	}
	return out
}

func (l *lab) groupPids() []int {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var pids []int
	for _, e := range ents {
		if p, err := strconv.Atoi(e.Name()); err == nil && l.inGroup(p) {
			pids = append(pids, p)
		}
	}
	return pids
}

// inGroup: pid lives (a zombie does not) and belongs to the lab's group, whose leader does not count.
func (l *lab) inGroup(pid int) bool {
	if l.group == 0 || pid == l.group {
		return false
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	s := string(raw)
	i := strings.LastIndex(s, ")")
	if i < 0 {
		return false
	}
	f := strings.Fields(s[i+1:]) // state, ppid, pgrp, ...
	return len(f) > 2 && f[0] != "Z" && f[2] == strconv.Itoa(l.group)
}
