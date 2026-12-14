//go:build !windows

package agent

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"
)

func startFakeJiuwenSwarmWithScript(t *testing.T, script, recordPath string) *Session {
	t.Helper()

	fakePath := filepath.Join(t.TempDir(), jiuwenSwarmBinary)
	writeTestExecutable(t, fakePath, []byte(script))

	backend, err := New("jiuwenswarm", Config{ExecutablePath: fakePath, Logger: slog.Default()})
	if err != nil {
		t.Fatalf("new jiuwenswarm backend: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	session, err := backend.Execute(ctx, "prompt-ignored", ExecOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	return session
}

func startFakeJiuwenSwarm(t *testing.T) (*Session, string) {
	t.Helper()

	recordPath := filepath.Join(t.TempDir(), "frames.jsonl")
	return startFakeJiuwenSwarmWithScript(t, fakeACPRecordingScript(recordPath, "ses_new", `{}`), recordPath), recordPath
}

// TestJiuwenSwarmCompletedRunPublishesTerminalBoundary checks that a completed run is already decided when its result reaches the daemon.
func TestJiuwenSwarmCompletedRunPublishesTerminalBoundary(t *testing.T) {
	t.Parallel()

	session, _ := startFakeJiuwenSwarm(t)
	select {
	case result := <-session.Result:
		if result.Status != "completed" || session.TerminalObserved == nil || !session.TerminalObserved() {
			t.Fatalf("result = %+v, terminal boundary offered = %v", result, session.TerminalObserved != nil)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for result")
	}
}
