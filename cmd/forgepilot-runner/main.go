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
	"strings"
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
	var serviceReason string
	defer func() {
		if serviceReason != "" {
			observability.Current().RunnerFailure(serviceReason)
		} else if result != nil {
			observability.Record(failure)
		}
	}()
	flags := flag.NewFlagSet("forgepilot-runner", flag.ContinueOnError)
	socket := flags.String("socket", "/run/forgepilot/runner.sock", "private runner Unix socket")
	config := flags.String("config", "/etc/forgepilot/config.json", "operator live configuration")
	health := flags.Bool("healthcheck", false, "probe runner and local test images, then exit")
	doctor := flags.Bool("doctor", false, "check configuration, Docker CPU capacity and local test images without starting a worker")
	if done, err := observability.ParseFlagsWithVersion(flags, os.Args[1:], pilot.SoftwareVersion); done || err != nil {
		return err
	}
	if *doctor {
		defer func() {
			if result != nil {
				hint := runner.DeploymentHint(result)
				if hint == "" {
					hint = "use the non-root Linux runner without application credentials and check its live configuration"
				}
				result = errors.New("Runner preflight: " + hint)
				fmt.Fprintln(os.Stderr, result)
			}
		}()
		if *health || flags.NArg() != 0 {
			return errors.New("conflicting doctor flags")
		}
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
	if hasCredentials(os.Environ()) {
		return errors.New("do not pass application credentials to the runner")
	}
	failure = observability.ConfigFailed
	cfg, err := pilot.ReadConfig(*config)
	if err != nil {
		return err
	}
	failure = observability.ServiceFailed
	sidecar := runner.Sidecar{Probe: os.Getenv("FORGEPILOT_RUNNER_PROBE")}
	if *doctor {
		if err := sidecar.Doctor(ctx, cfg); err != nil {
			return err
		}
		fmt.Println("Runner preflight passed. No sandbox launched.")
		return nil
	}
	if err := sidecar.Serve(ctx, *socket, cfg); err != nil {
		serviceReason = runner.ServiceFailureReason(err)
		return err
	}
	observability.Record(observability.Stopped)
	return nil
}

func hasCredentials(env []string) bool {
	for _, pair := range env {
		key, value, _ := strings.Cut(pair, "=")
		if value == "" {
			continue
		}
		switch strings.TrimSuffix(key, "_FILE") {
		case "FORGEPILOT_TOKEN", "FORGEPILOT_GITHUB_TOKEN", "FORGEPILOT_PRIVATE_KEY", "FORGEPILOT_WEBHOOK_SECRET",
			"GH_TOKEN", "GITHUB_TOKEN", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY":
			return true
		}
		if strings.HasPrefix(key, "FORGEPILOT_MODEL_KEY") || strings.HasPrefix(key, "FORGEPILOT_PROVIDER_") {
			return true
		}
	}
	return false
}
