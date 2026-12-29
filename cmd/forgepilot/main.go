package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
	"forgepilot/internal/pilot"
	"forgepilot/internal/runner"
	"forgepilot/internal/web"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
func run() error {
	config := flag.String("config", "", "JSON configuration (defaults to offline demo)")
	addr := flag.String("listen", "", "override listen address")
	data := flag.String("data", "", "override state directory")
	validate := flag.Bool("check", false, "validate configuration and exit")
	health := flag.Bool("healthcheck", false, "probe the container readiness endpoint and exit")
	socket := flag.String("runner-socket", "", "live mode: connect to a dedicated test runner over this Unix socket")
	checkState := flag.String("check-state", "", "validate demo or live state from stdin without starting")
	flag.Parse()
	if *checkState != "" {
		return pilot.CheckState(*checkState, os.Stdin)
	}
	if *health {
		return healthcheck()
	}
	c, err := pilot.ReadConfig(*config)
	if err != nil {
		return err
	}
	if *addr != "" {
		c.Listen = *addr
	}
	if *data != "" {
		c.Data = *data
	}
	if err = c.Validate(); err != nil {
		return err
	}
	if *validate {
		log.Println("configuration OK")
		return nil
	}
	token, err := secret("FORGEPILOT_TOKEN")
	if err != nil {
		return err
	}
	host, _, _ := net.SplitHostPort(c.Listen)
	if (c.Mode == "live" || !pilot.IsLocal(host)) && len(token) < 24 {
		return errors.New("set FORGEPILOT_TOKEN (at least 24 bytes) for live or non-loopback listeners")
	}
	gh := &forge.Client{}
	var hookSecret string
	ai := &agent.Client{}
	test := c.Sandbox.Test
	var sidecar *runner.Client
	if *socket != "" {
		if c.Mode != "live" {
			return errors.New("-runner-socket requires live configuration")
		}
		sidecar = runner.NewClient(*socket)
		test = sidecar.Test
	} else if c.Mode == "live" {
		slots := c.Workers
		if c.Sandbox != nil && c.Sandbox.Slots > 0 {
			slots = c.Sandbox.Slots
		}
		test = limitTests(test, slots)
	}
	if c.Mode == "live" {
		gh.Token, err = secret("FORGEPILOT_GITHUB_TOKEN")
		if err != nil {
			return err
		}
		if gh.Token == "" {
			gh.AppID = os.Getenv("FORGEPILOT_APP_ID")
			gh.InstallationID = os.Getenv("FORGEPILOT_INSTALLATION_ID")
			if gh.AppID == "" || gh.InstallationID == "" {
				return errors.New("configure a GitHub installation or FORGEPILOT_GITHUB_TOKEN")
			}
			key, err := os.ReadFile(os.Getenv("FORGEPILOT_PRIVATE_KEY_FILE"))
			if err != nil {
				return err
			}
			gh.PrivateKey = string(key)
		}
		modelKey, err := secret("FORGEPILOT_MODEL_KEY")
		if err != nil {
			return err
		}
		hookSecret, err = secret("FORGEPILOT_WEBHOOK_SECRET")
		if err != nil {
			return err
		}
		if err = web.ValidateWebhookSecret(hookSecret); err != nil {
			return err
		}
		if hookSecret != "" && (hookSecret == token || hookSecret == gh.Token || hookSecret == modelKey) {
			return errors.New("use a dedicated webhook secret")
		}
		ai = &agent.Client{APIKey: modelKey, BaseURL: c.Endpoint, Model: c.Model, ReviewModel: c.Reviewer}
		if sidecar == nil {
			if _, err = exec.LookPath("docker"); err != nil {
				return fmt.Errorf("live testing requires Docker or -runner-socket: %w", err)
			}
		}
	}
	keys, err := providerSecrets(c, "/run/secrets/forgepilot")
	if err != nil {
		return err
	}
	pools, err := modelKeyPools(c, "/run/secrets/forgepilot", ai.APIKey, keys)
	if err != nil {
		return err
	}
	e, err := pilot.Open(c, gh, ai, test)
	if err != nil {
		return err
	}
	defer e.Close()
	if hookSecret != "" {
		e.EnableWebhooks()
	}
	e.SetProviderKeys(keys)
	e.SetProviderPools(pools)
	if sidecar != nil {
		e.SetRunnerProbe(sidecar.Ping)
	}
	listener, err := net.Listen("tcp", c.Listen)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	srv := &http.Server{Handler: web.Handler(e, token, hookSecret), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, WriteTimeout: 4 * time.Minute, MaxHeaderBytes: 16384, BaseContext: func(net.Listener) context.Context { return ctx }}
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(listener) }()
	log.Printf("ForgePilot [%s] http://%s   state=%s", c.Mode, listener.Addr(), c.Data)
	select {
	case <-ctx.Done():
	case err = <-failed:
		cancel()
	}
	deadline, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	if shutdown := srv.Shutdown(deadline); shutdown != nil {
		return shutdown
	}
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Keep the same deployment ceiling when using Docker directly. Increasing
// online task concurrency must not raise the sidecar or local sandbox limit.
func limitTests(test pilot.Tester, limit int) pilot.Tester {
	slots := make(chan struct{}, limit)
	return func(ctx context.Context, image string, cmd []string, files map[string]string) (string, error) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			return test(ctx, image, cmd, files)
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}
