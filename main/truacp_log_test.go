// Copyright 2025-2026 Nuvolaris Inc
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published
// by the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package main

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func withTruacpLog(t *testing.T) *truacpLog {
	t.Helper()
	workspace := WorkspaceDir
	WorkspaceDir = t.TempDir()
	t.Cleanup(func() {
		currentTruacpLog.close()
		currentTruacpLog = nil
		WorkspaceDir = workspace
	})
	l := startTruacpLog()
	if l == nil {
		t.Fatal("log not opened")
	}
	return l
}

func readTruacpLog(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(truacpLogPath())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func runTruacpStub(t *testing.T, l *truacpLog, script string, whileRunning func(*exec.Cmd)) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Stdout = l.output()
	cmd.Stderr = cmd.Stdout
	cmd.WaitDelay = 200 * time.Millisecond
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := watchTruacp(cmd, l)
	if whileRunning != nil {
		whileRunning(cmd)
	}
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("exit not reported")
	}
}

func TestTruacpLogClearedAtStartAndPrivate(t *testing.T) {
	old := withTruacpLog(t)
	old.event("first run")
	os.Chmod(truacpLogPath(), 0644)
	startTruacpLog().event("second run")
	old.event("late event")

	got := readTruacpLog(t)
	if strings.Contains(got, "first run") || strings.Contains(got, "late event") || !strings.Contains(got, "[trustant] second run") {
		t.Fatalf("unexpected log: %q", got)
	}
	info, _ := os.Stat(truacpLogPath())
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode = %v", info.Mode())
	}
}

func TestTruacpLogRecordsUnexpectedExitAndOutput(t *testing.T) {
	l := withTruacpLog(t)
	runTruacpStub(t, l, "echo boom >&2; exit 3", nil)
	got := readTruacpLog(t)
	if !strings.Contains(got, "boom\n") || !strings.Contains(got, "exit UNEXPECTED code=3") {
		t.Fatalf("unexpected log: %q", got)
	}
}

func TestTruacpLogRecordsKill(t *testing.T) {
	l := withTruacpLog(t)
	runTruacpStub(t, l, "sleep 30", func(cmd *exec.Cmd) { killPgid(cmd.Process.Pid) })
	if got := readTruacpLog(t); !strings.Contains(got, `exit UNEXPECTED signal="killed"`) || !strings.Contains(got, "out of memory") {
		t.Fatalf("unexpected log: %q", got)
	}
}

func TestTruacpLogRecordsRequestedStop(t *testing.T) {
	l := withTruacpLog(t)
	runTruacpStub(t, l, "sleep 30", func(cmd *exec.Cmd) {
		expectTruacpStop("asked")
		expectTruacpStop("later reason")
		killPgid(cmd.Process.Pid)
	})
	if got := readTruacpLog(t); !strings.Contains(got, "exit expected") || !strings.Contains(got, `reason="asked"`) || strings.Contains(got, "UNEXPECTED") {
		t.Fatalf("unexpected log: %q", got)
	}
}

func TestTruacpLogExitNotHiddenBySurvivingChild(t *testing.T) {
	l := withTruacpLog(t)
	runTruacpStub(t, l, "sleep 30 & exit 4", func(cmd *exec.Cmd) {
		t.Cleanup(func() { killPgid(cmd.Process.Pid) })
	})
	if got := readTruacpLog(t); !strings.Contains(got, "code=4") {
		t.Fatalf("unexpected log: %q", got)
	}
}

func TestTruacpLogKeepsTheLatestEventsWhenFull(t *testing.T) {
	limit := truacpLogMaxBytes
	truacpLogMaxBytes = 1000
	defer func() { truacpLogMaxBytes = limit }()
	l := withTruacpLog(t)
	for i := 0; i < 100; i++ {
		l.event("event-%03d", i)
	}
	got := readTruacpLog(t)
	if int64(len(got)) > truacpLogMaxBytes+200 || !strings.Contains(got, "event-099") || strings.Contains(got, "event-000") {
		t.Fatalf("len=%d log: %q", len(got), got)
	}
}

func TestTruacpLogUnavailableDoesNotBlock(t *testing.T) {
	withTruacpLog(t)
	WorkspaceDir += "/missing"
	l := startTruacpLog()
	if l != nil {
		t.Fatal("expected no log")
	}
	expectTruacpStop("x")
	runTruacpStub(t, l, "exit 0", nil)
}

func TestTruacpLogServerRestartNote(t *testing.T) {
	withTruacpLog(t)
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	noteTruacpServerRestart(cmd.Process.Pid)
	killPgid(cmd.Process.Pid)
	cmd.Wait()
	noteTruacpServerRestart(cmd.Process.Pid)
	got := readTruacpLog(t)
	if !strings.Contains(got, "Trustant server restarted") || !strings.Contains(got, "already gone") {
		t.Fatalf("unexpected log: %q", got)
	}
}
