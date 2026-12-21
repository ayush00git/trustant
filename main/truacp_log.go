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
	"bytes"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// truacpLogMaxBytes bounds the diagnostic log; when it is full the older half
// is dropped, because the events before a stop are the ones that matter.
var truacpLogMaxBytes int64 = 5 * 1024 * 1024

// truacpLog is the diagnostic log of one TruACP run, $WORKSPACE_DIR/truacp.err
// (spec/338-truacp-log.md). A nil *truacpLog is valid and records nothing: a
// log that cannot be opened must never block a launch.
type truacpLog struct {
	mu         sync.Mutex
	file       *os.File
	size       int64
	stopReason string
	started    time.Time
}

// currentTruacpLog is the log of the latest TruACP started by this server.
var (
	currentTruacpLogMu sync.Mutex
	currentTruacpLog   *truacpLog
)

func truacpLogPath() string {
	return filepath.Join(WorkspaceDir, "truacp.err")
}

// startTruacpLog clears the log and makes it the current one.
func startTruacpLog() *truacpLog {
	currentTruacpLogMu.Lock()
	defer currentTruacpLogMu.Unlock()
	// A late exit event of the previous run must not land in the new log.
	currentTruacpLog.close()
	currentTruacpLog = nil

	file, err := os.OpenFile(truacpLogPath(), os.O_CREATE|os.O_RDWR|os.O_TRUNC|os.O_APPEND, 0600)
	if err != nil {
		log.Printf("Warning: TruACP diagnostic log not available: %s", err)
		return nil
	}
	if err := file.Chmod(0600); err != nil {
		log.Printf("Warning: failed to protect the TruACP diagnostic log: %s", err)
	}
	currentTruacpLog = &truacpLog{file: file, started: time.Now()}
	return currentTruacpLog
}

// expectTruacpStop records why Trustant is about to stop TruACP, so its exit is
// not reported as unexpected. The first reason wins.
func expectTruacpStop(reason string) {
	currentTruacpLogMu.Lock()
	defer currentTruacpLogMu.Unlock()
	l := currentTruacpLog
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopReason == "" {
		l.stopReason = reason
	}
}

func truacpLogLine(format string, args ...any) string {
	return time.Now().Format(time.RFC3339) + " [trustant] " + fmt.Sprintf(format, args...) + "\n"
}

func (l *truacpLog) event(format string, args ...any) {
	if l != nil {
		io.WriteString(l, truacpLogLine(format, args...))
	}
}

// output returns where TruACP's stdout and stderr go: the server console, and
// the log when there is one.
func (l *truacpLog) output() io.Writer {
	if l == nil {
		return os.Stdout
	}
	return io.MultiWriter(os.Stdout, l)
}

// Write never fails: an error would close TruACP's output pipe, and a full disk
// must not stop the process being diagnosed.
func (l *truacpLog) Write(data []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return len(data), nil
	}
	chunk := data
	if half := truacpLogMaxBytes / 2; int64(len(chunk)) > half {
		chunk = chunk[int64(len(chunk))-half:]
	}
	if l.size+int64(len(chunk)) > truacpLogMaxBytes {
		l.dropOlderHalfLocked()
	}
	n, _ := l.file.Write(chunk)
	l.size += int64(n)
	return len(data), nil
}

func (l *truacpLog) dropOlderHalfLocked() {
	keep := truacpLogMaxBytes / 2
	if keep > l.size {
		keep = l.size
	}
	tail := make([]byte, keep)
	n, err := l.file.ReadAt(tail, l.size-keep)
	if err != nil && err != io.EOF {
		n = 0
	}
	tail = tail[:n]
	if i := bytes.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	}
	if err := l.file.Truncate(0); err != nil {
		return
	}
	written, _ := l.file.Write(append([]byte(truacpLogLine("log_truncated older events dropped")), tail...))
	l.size = int64(written)
}

func (l *truacpLog) close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		l.file.Close()
		l.file = nil
	}
}

// exited records the end of TruACP: how it ended, after how long, and whether
// Trustant asked for it.
func (l *truacpLog) exited(state *os.ProcessState, waitErr error) {
	if l == nil {
		return
	}
	l.mu.Lock()
	reason := l.stopReason
	l.mu.Unlock()

	how := fmt.Sprintf("error=%q", fmt.Sprint(waitErr))
	hint := ""
	if state != nil {
		how = fmt.Sprintf("code=%d", state.ExitCode())
		if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			how = fmt.Sprintf("signal=%q", ws.Signal().String())
			if ws.Signal() == syscall.SIGKILL {
				hint = ` hint="killed from outside: possibly out of memory, check dmesg or the pod's last state"`
			}
		}
	}
	uptime := time.Since(l.started).Round(time.Millisecond)
	if reason != "" {
		l.event("exit expected %s uptime=%s reason=%q", how, uptime, reason)
		return
	}
	l.event("exit UNEXPECTED %s uptime=%s%s", how, uptime, hint)
}

// watchTruacp waits for the whole life of a started TruACP, records its exit
// and returns the channel that delivers it.
func watchTruacp(cmd *exec.Cmd, l *truacpLog) <-chan error {
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		l.exited(cmd.ProcessState, err)
		if err != nil {
			log.Printf("truacp: exited: %s (see %s)", err, truacpLogPath())
		}
		exited <- err
	}()
	return exited
}

// noteTruacpServerRestart appends to the log left by the previous server what
// this one found: TruACP still running, and stopped now, or already gone.
func noteTruacpServerRestart(pgid int) {
	file, err := os.OpenFile(truacpLogPath(), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return // no log: TruACP was never started with one
	}
	defer file.Close()
	if syscall.Kill(-pgid, 0) == nil {
		io.WriteString(file, truacpLogLine("stop reason=%q pgid=%d", "Trustant server restarted", pgid))
	} else {
		io.WriteString(file, truacpLogLine("server_restart TruACP was already gone pgid=%d", pgid))
	}
}
