package main

import (
	"fmt"
	"io"
	"log"
	"os"
)

// maxLogFileBytes is the size above which the log file is rotated at startup.
const maxLogFileBytes = 10 << 20

// openLogFile makes the standard logger write to the file as well as to stderr. A service has no console
// (on Windows the agent runs from Task Scheduler), so without a file its messages would be lost.
// A file larger than maxLogFileBytes is moved to <path>.1 first (one backup is kept). The returned
// function closes the file.
func openLogFile(path string) (func(), error) {
	if info, err := os.Stat(path); err == nil && info.Size() > maxLogFileBytes {
		_ = os.Remove(path + ".1")
		if err := os.Rename(path, path+".1"); err != nil {
			return nil, fmt.Errorf("cannot rotate %s: %w", path, err)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cannot open %s: %w", path, err)
	}
	log.SetOutput(io.MultiWriter(os.Stderr, f))
	return func() {
		log.SetOutput(os.Stderr)
		_ = f.Close()
	}, nil
}
