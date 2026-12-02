package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"
)

// The app keeps a log in its settings folder (%APPDATA%\VideoSecurityLookup\app.log) so that
// when something goes wrong on the camera PC there is a record of it: startup, exports step by
// step, what Blue Iris replied, errors, and crashes. It holds no passwords.

func logPath() string   { return filepath.Join(configDir(), "app.log") }
func crashPath() string { return filepath.Join(configDir(), "crash.log") }

// setupLogging sends log output to app.log (and the console window) and makes the Go runtime
// write any crash report to crash.log as well, since the console window closes when the app dies.
func setupLogging() {
	if err := os.MkdirAll(configDir(), 0o700); err != nil {
		return
	}
	if fi, err := os.Stat(logPath()); err == nil && fi.Size() > 5<<20 {
		_ = os.Rename(logPath(), logPath()+".old") // keep it small: one previous log is enough
	}
	if f, err := os.OpenFile(logPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(io.MultiWriter(f, os.Stdout))
	}
	if f, err := os.OpenFile(crashPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintf(f, "--- started %s (version %s) ---\n", time.Now().Format(time.DateTime), version)
		_ = debug.SetCrashOutput(f, debug.CrashOptions{})
	}
}

// safeGo runs f in the background; a panic is logged with its stack instead of closing the app.
func safeGo(name string, f func()) {
	go func() {
		defer recoverLog(name, nil)
		f()
	}()
}

// recoverLog is deferred at the top of background work. It logs a panic and, if onPanic is
// given, passes it a short message.
func recoverLog(name string, onPanic func(msg string)) {
	if r := recover(); r != nil {
		log.Printf("PANIC in %s: %v\n%s", name, r, debug.Stack())
		if onPanic != nil {
			onPanic(fmt.Sprintf("unexpected problem (%v); details are in app.log", r))
		}
	}
}
