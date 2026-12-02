package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func restoreLogOutput(t *testing.T) {
	t.Helper()
	prev := log.Writer()
	t.Cleanup(func() { log.SetOutput(prev) })
}

func TestOpenLogFile_WritesToFile(t *testing.T) {
	restoreLogOutput(t)
	path := filepath.Join(t.TempDir(), "agent.log")

	closeLog, err := openLogFile(path)
	if err != nil {
		t.Fatalf("openLogFile: %v", err)
	}
	log.Print("hello from the agent")
	closeLog()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "hello from the agent") {
		t.Fatalf("log file content: %q", data)
	}
}

func TestOpenLogFile_AppendsToExistingFile(t *testing.T) {
	restoreLogOutput(t)
	path := filepath.Join(t.TempDir(), "agent.log")
	if err := os.WriteFile(path, []byte("old line\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	closeLog, err := openLogFile(path)
	if err != nil {
		t.Fatalf("openLogFile: %v", err)
	}
	log.Print("new line")
	closeLog()

	data, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(data), "old line\n") || !strings.Contains(string(data), "new line") {
		t.Fatalf("log file content: %q", data)
	}
}

func TestOpenLogFile_RotatesLargeFile(t *testing.T) {
	restoreLogOutput(t)
	path := filepath.Join(t.TempDir(), "agent.log")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), maxLogFileBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}

	closeLog, err := openLogFile(path)
	if err != nil {
		t.Fatalf("openLogFile: %v", err)
	}
	log.Print("after rotation")
	closeLog()

	backup, err := os.Stat(path + ".1")
	if err != nil || backup.Size() != maxLogFileBytes+1 {
		t.Fatalf("the old log must be kept as .1: %v", err)
	}
	fresh, _ := os.ReadFile(path)
	if len(fresh) > 1024 || !strings.Contains(string(fresh), "after rotation") {
		t.Fatalf("the new log must start empty, got %d bytes", len(fresh))
	}
}

func TestOpenLogFile_FailsWhenDirectoryIsMissing(t *testing.T) {
	restoreLogOutput(t)
	if _, err := openLogFile(filepath.Join(t.TempDir(), "no-such-dir", "agent.log")); err == nil {
		t.Fatal("expected an error for a missing directory")
	}
}
