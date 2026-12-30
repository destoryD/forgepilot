// Package observability emits fixed operational events. It intentionally has
// no public entry point accepting arbitrary messages, errors or attributes.
package observability

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
)

type Service string

const (
	Control Service = "control"
	Runner  Service = "runner"
)

type Logger struct{ log *slog.Logger }

var current atomic.Pointer[Logger]

func Current() *Logger {
	if l := current.Load(); l != nil {
		return l
	}
	return silent
}

var silent = &Logger{slog.New(slog.DiscardHandler)}

func New(service Service, format, level string, out io.Writer) (*Logger, error) {
	if service != Control && service != Runner || out == nil {
		return nil, errors.New("invalid logging destination")
	}
	opts := &slog.HandlerOptions{}
	level = strings.ToLower(strings.TrimSpace(level))
	switch level {
	case "", "info":
	case "debug":
		opts.Level = slog.LevelDebug
	case "warn":
		opts.Level = slog.LevelWarn
	case "error":
		opts.Level = slog.LevelError
	case "off":
	default:
		return nil, errors.New("invalid FORGEPILOT_LOG_LEVEL")
	}
	var handler slog.Handler
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text":
		handler = slog.NewTextHandler(out, opts)
	case "json":
		handler = slog.NewJSONHandler(out, opts)
	default:
		return nil, errors.New("invalid FORGEPILOT_LOG_FORMAT")
	}
	if level == "off" {
		return silent, nil
	}
	return &Logger{slog.New(handler).With("service", string(service))}, nil
}

// Configure runs once in each binary, before parsing flags or serving traffic.
// net/http and other library diagnostics may contain untrusted text. Convert
// them to a constant event instead of attaching them to a structured message.
func Configure(service Service) error {
	l, err := New(service, os.Getenv("FORGEPILOT_LOG_FORMAT"), os.Getenv("FORGEPILOT_LOG_LEVEL"), os.Stderr)
	if err != nil {
		return err
	}
	current.Store(l)
	log.SetOutput(redactedWriter{l})
	return nil
}

type redactedWriter struct{ l *Logger }

func (w redactedWriter) Write(p []byte) (int, error) {
	w.l.log.Error("internal_diagnostic")
	return len(p), nil
}

func (l *Logger) HTTPErrorLog() *log.Logger {
	return log.New(redactedWriter{l}, "", 0)
}

// ParseFlagsWithVersion handles the standalone offline version probe for
// both commands. Check all arguments first: flag parsing stops at -help,
// -- or a positional argument, which must never hide a mixed invocation.
func ParseFlagsWithVersion(fs *flag.FlagSet, args []string, version string) (done bool, err error) {
	fs.Bool("version", false, "print the software version and exit (use alone)")
	for _, arg := range args {
		name, _, assigned := strings.Cut(arg, "=")
		if name != "-version" && name != "--version" {
			continue
		}
		if assigned || len(args) != 1 {
			return false, errors.New("use -version alone")
		}
		if _, err := fmt.Fprintln(os.Stdout, fs.Name(), version); err != nil {
			return false, errors.New("cannot report software version")
		}
		return true, nil
	}
	return ParseFlags(fs, args)
}

// The standard flag package prints raw arguments on errors. Keep help useful,
// while preventing invalid values or paths from entering container logs.
func ParseFlags(fs *flag.FlagSet, args []string) (bool, error) {
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(os.Stdout)
			fmt.Fprintln(os.Stdout, "Usage of "+fs.Name()+":")
			fs.PrintDefaults()
			return true, nil
		}
		return false, errors.New("invalid command flags")
	}
	return false, nil
}

type Event uint8

const (
	Starting Event = iota
	Stopped
	FlagsFailed
	ConfigFailed
	ConfigChecked
	StateInvalid
	CredentialsInvalid
	RuntimeUnavailable
	OpenFailed
	ListenFailed
	HealthFailed
	ServiceFailed
	ScanFailed
	SyncFailed
	RunnerUnavailable
	RunnerReady
	StorageFailed
	WebhookFailed
	GitHubCooldownFailed
	StateCommitPending
	StateCleanupSyncFailed
)

var events = [...]struct {
	level slog.Level
	name  string
}{
	Starting:               {slog.LevelInfo, "service_started"},
	Stopped:                {slog.LevelInfo, "service_stopped"},
	FlagsFailed:            {slog.LevelError, "invalid_flags"},
	ConfigFailed:           {slog.LevelError, "configuration_failed"},
	ConfigChecked:          {slog.LevelInfo, "configuration_checked"},
	StateInvalid:           {slog.LevelError, "state_check_failed"},
	CredentialsInvalid:     {slog.LevelError, "credentials_invalid"},
	RuntimeUnavailable:     {slog.LevelError, "runtime_unavailable"},
	OpenFailed:             {slog.LevelError, "state_open_failed"},
	ListenFailed:           {slog.LevelError, "listen_failed"},
	HealthFailed:           {slog.LevelError, "health_probe_failed"},
	ServiceFailed:          {slog.LevelError, "service_failed"},
	ScanFailed:             {slog.LevelWarn, "scan_failed"},
	SyncFailed:             {slog.LevelWarn, "pr_sync_failed"},
	RunnerUnavailable:      {slog.LevelWarn, "runner_unavailable"},
	RunnerReady:            {slog.LevelInfo, "runner_ready"},
	StorageFailed:          {slog.LevelError, "state_write_failed"},
	WebhookFailed:          {slog.LevelWarn, "webhook_failed"},
	GitHubCooldownFailed:   {slog.LevelWarn, "github_cooldown_failed"},
	StateCommitPending:     {slog.LevelError, "state_precommit_found"},
	StateCleanupSyncFailed: {slog.LevelWarn, "state_cleanup_sync_failed"},
}

func Record(event Event) {
	if int(event) >= len(events) {
		return
	}
	e := events[event]
	Current().log.Log(context.Background(), e.level, e.name)
}

// RunnerFailure keeps the service_failed event and rejects arbitrary details.
func (l *Logger) RunnerFailure(reason string) {
	switch reason {
	case "daemon", "cpu", "image", "timeout", "canceled", "listen":
	default:
		reason = "unknown"
	}
	e := events[ServiceFailed]
	l.log.Log(context.Background(), e.level, e.name, "reason", reason)
}
