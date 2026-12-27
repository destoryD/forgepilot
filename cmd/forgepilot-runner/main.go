// forgepilot-runner has Docker access. Do not pass application credentials
// to this process or expose the daemon socket to the web container.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"forgepilot/internal/pilot"
	"forgepilot/internal/runner"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	socket := flag.String("socket", "/run/forgepilot/runner.sock", "private runner Unix socket")
	config := flag.String("config", "/etc/forgepilot/config.json", "operator live configuration")
	health := flag.Bool("healthcheck", false, "probe runner and local test images, then exit")
	flag.Parse()
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		return errors.New("run the sidecar as a non-root user on Linux")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *health {
		return runner.NewClient(*socket).Ping(ctx)
	}
	for _, key := range []string{"FORGEPILOT_TOKEN", "FORGEPILOT_GITHUB_TOKEN", "FORGEPILOT_MODEL_KEY", "FORGEPILOT_PRIVATE_KEY_FILE", "GH_TOKEN", "GITHUB_TOKEN", "OPENAI_API_KEY"} {
		if os.Getenv(key) != "" {
			return errors.New("do not pass application credentials to the runner")
		}
	}
	cfg, err := pilot.ReadConfig(*config)
	if err != nil {
		return err
	}
	return runner.Serve(ctx, *socket, cfg)
}
