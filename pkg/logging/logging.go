// Package logging initialises the global slog logger from the
// SUWU_LOG_LEVEL environment variable. Call Init once at program start.
//
// Logging policy:
//   - operational logs use slog directly (Info/Warn/Error/Debug) and obey
//     SUWU_LOG_LEVEL;
//   - developer diagnostics use Devf, which is silent unless SUWU_DEV=true;
//   - CLI failures use log.Fatalf, because they are user-facing errors.
package logging

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
)

type earlyEntry struct {
	msg   string
	attrs []slog.Attr
}

var earlyLog []earlyEntry

// DevEnabled reports whether developer diagnostics are enabled. It uses the
// same switch as the dev banner and the dev notify socket: SUWU_DEV=true.
func DevEnabled() bool { return os.Getenv("SUWU_DEV") == "true" }

// devLogger writes developer diagnostics at debug level regardless of
// SUWU_LOG_LEVEL, so a dev session does not need SUWU_LOG_LEVEL=debug just to
// see trace output.
var devLogger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
	Level: slog.LevelDebug,
}))

// Devf logs a developer diagnostic under category. It is a no-op unless
// SUWU_DEV=true, so production binaries stay quiet. Use it for temporary or
// trace output (for example the static-serve CORS decision); operational
// logs belong in slog and CLI failures in log.Fatalf.
func Devf(category, format string, args ...any) {
	if !DevEnabled() {
		return
	}
	devLogger.Debug(fmt.Sprintf(format, args...), "category", category)
}

// Debug caches a log message before the logger is initialised.
func Debug(msg string, args ...slog.Attr) {
	earlyLog = append(earlyLog, earlyEntry{msg: msg, attrs: args})
}

// Init configures the default slog logger at the default level (error).
func Init() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelError,
	})))
}

// Reinit re-reads SUWU_LOG_LEVEL from the environment and reconfigures
// the default logger. If debug level is active, flushes cached early logs.
func Reinit() {
	lvl := parseLevel(os.Getenv("SUWU_LOG_LEVEL"))
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: lvl,
	})))
	if lvl <= slog.LevelDebug {
		for _, e := range earlyLog {
			anyArgs := make([]any, 0, len(e.attrs))
			for _, a := range e.attrs {
				anyArgs = append(anyArgs, a)
			}
			slog.Debug(e.msg, anyArgs...)
		}
	}
	earlyLog = nil
}

func parseLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelError
	}
}
