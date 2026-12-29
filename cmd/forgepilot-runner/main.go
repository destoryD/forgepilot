// forgepilot-runner has Docker access. Do not pass application credentials
// to this process or expose the daemon socket to the web container.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"forgepilot/internal/observability"
	"forgepilot/internal/pilot"
	"forgepilot/internal/runner"
)

func main() {
	if err := observability.Configure(observability.Runner); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := run(); err != nil {
		os.Exit(1)
	}
}

func run() (result error) {
	failure := observability.FlagsFailed
	defer func() {
		if result != nil {
			observability.Record(failure)
		}
	}()
	flags := flag.NewFlagSet("forgepilot-runner", flag.ContinueOnError)
	socket := flags.String("socket", "/run/forgepilot/runner.sock", "private runner Unix socket")
	config := flags.String("config", "/etc/forgepilot/config.json", "operator live configuration")
	health := flags.Bool("healthcheck", false, "probe runner and local test images, then exit")
	if help, err := observability.ParseFlags(flags, os.Args[1:]); help || err != nil {
		return err
	}
	failure = observability.RuntimeUnavailable
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		return errors.New("run the sidecar as a non-root user on Linux")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *health {
		failure = observability.HealthFailed
		return runner.NewClient(*socket).Ping(ctx)
	}
	failure = observability.CredentialsInvalid
	for _, key := range []string{"FORGEPILOT_TOKEN", "FORGEPILOT_GITHUB_TOKEN", "FORGEPILOT_MODEL_KEY", "FORGEPILOT_PRIVATE_KEY_FILE", "GH_TOKEN", "GITHUB_TOKEN", "OPENAI_API_KEY"} {
		if os.Getenv(key) != "" {
			return errors.New("do not pass application credentials to the runner")
		}
	}
	failure = observability.ConfigFailed
	cfg, err := pilot.ReadConfig(*config)
	if err != nil {
		return err
	}
	failure = observability.ServiceFailed
	if err := runner.Serve(ctx, *socket, cfg); err != nil {
		return err
	}
	observability.Record(observability.Stopped)
	return nil
}
