package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
	"forgepilot/internal/observability"
	"forgepilot/internal/pilot"
	"forgepilot/internal/runner"
	"forgepilot/internal/web"
)

func main() {
	if err := observability.Configure(observability.Control); err != nil {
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
	flags := flag.NewFlagSet("forgepilot", flag.ContinueOnError)
	var config, settingsBase string
	var configCount int
	flags.Func("config", "JSON configuration (defaults to offline demo)", func(path string) error {
		configCount++
		config = path
		return nil
	})
	flags.Func("settings-base", "with -check and -config, compare a saved deployment fingerprint", func(base string) error {
		if settingsBase != "" || len(base) != 64 {
			return errors.New("expected one settings base")
		}
		settingsBase = base
		return nil
	})
	addr := flags.String("listen", "", "override listen address")
	data := flags.String("data", "", "override state directory")
	validate := flags.Bool("check", false, "validate configuration and exit")
	doctor := flags.Bool("doctor", false, "check deployment inputs locally, without opening state or contacting external services")
	health := flags.Bool("healthcheck", false, "probe the container readiness endpoint and exit")
	socket := flags.String("runner-socket", "", "live mode: connect to a dedicated test runner over this Unix socket")
	checkState := flags.String("check-state", "", "validate demo or live state from stdin without starting")
	checkReview := flags.String("check-restore-review", "", "validate paused live restore and required review from stdin")
	var scanMode string
	flags.Func("check-scan-receipts", "validate demo or live state from stdin and require scan receipts", func(mode string) error {
		if scanMode != "" || mode != "demo" && mode != "live" {
			return errors.New("expected one mode: demo or live")
		}
		scanMode = mode
		return nil
	})
	var decisions bool
	flags.Func("check-review-decisions", "validate live state from stdin and require a recorded review rejection", func(mode string) error {
		if decisions || mode != "live" {
			return errors.New("expected one mode: live")
		}
		decisions = true
		return nil
	})
	var reviewFeedback bool
	flags.Func("check-review-feedback", "validate live state from stdin and require review feedback needing safe recovery", func(mode string) error {
		if reviewFeedback || mode != "live" {
			return errors.New("expected one mode: live")
		}
		reviewFeedback = true
		return nil
	})
	var reviewCompletion bool
	flags.Func("check-review-completion", "validate live state from stdin and require a potentially completed interrupted review", func(mode string) error {
		if reviewCompletion || mode != "live" {
			return errors.New("expected one mode: live")
		}
		reviewCompletion = true
		return nil
	})
	var reviewStop bool
	flags.Func("check-review-stop", "validate live state from stdin and require a recorded review stop", func(mode string) error {
		if reviewStop || mode != "live" {
			return errors.New("expected one mode: live")
		}
		reviewStop = true
		return nil
	})
	var planRejections bool
	flags.Func("check-plan-rejections", "validate live state from stdin and require a rejected planning receipt", func(mode string) error {
		if planRejections || mode != "live" {
			return errors.New("expected one mode: live")
		}
		planRejections = true
		return nil
	})
	const archiveFlag = "check-token-archive"
	var tokenArchive bool
	flags.Func(archiveFlag, "validate live state from stdin and require archived token usage", func(mode string) error {
		if tokenArchive || mode != "live" {
			return errors.New("expected one mode: live")
		}
		tokenArchive = true
		return nil
	})
	const scheduleFlag = "check-schedule-counts"
	var scheduleMode string
	flags.Func(scheduleFlag, "validate demo or live state from stdin and require a verified new-task count for a running or interrupted schedule", func(mode string) error {
		if scheduleMode != "" || mode != "demo" && mode != "live" {
			return errors.New("expected one mode: demo or live")
		}
		scheduleMode = mode
		return nil
	})
	var attemptSettings bool
	flags.Func("check-attempt-settings", "validate live state from stdin and require a dispatch settings reference", func(mode string) error {
		if attemptSettings || mode != "live" {
			return errors.New("expected one mode: live")
		}
		attemptSettings = true
		return nil
	})
	// Help may exit successfully and positional arguments can hide a probe
	// from flag.Parse. Neither should bypass validation or start the server.
	for i, arg := range os.Args[1:] {
		name, _, inline := strings.Cut(arg, "=")
		if i == 0 && (inline && len(os.Args) == 2 || !inline && len(os.Args) == 3) {
			continue
		}
		switch name {
		case "-" + archiveFlag, "--" + archiveFlag:
			return errors.New("use -check-token-archive live alone")
		case "-" + scheduleFlag, "--" + scheduleFlag:
			return errors.New("use -check-schedule-counts demo or live alone")
		}
	}
	if done, err := observability.ParseFlagsWithVersion(flags, os.Args[1:], pilot.SoftwareVersion); done || err != nil {
		return err
	}
	if tokenArchive {
		failure = observability.StateInvalid
		return pilot.CheckTokenArchive("live", os.Stdin)
	}
	if scheduleMode != "" {
		failure = observability.StateInvalid
		return pilot.CheckScheduleCounts(scheduleMode, os.Stdin)
	}
	if settingsBase != "" {
		conflict := !*validate || configCount != 1 || config == "" || flags.NArg() != 0
		flags.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "config", "check", "settings-base", "listen", "data", "runner-socket":
			default:
				conflict = true
			}
		})
		if conflict {
			return errors.New("conflicting settings base check flags")
		}
	}
	hint := "do not mix -doctor with other check modes or positional arguments"
	if *doctor {
		defer func() {
			if result != nil {
				// Never quote raw errors, paths or untrusted configuration.
				result = errors.New("Control preflight: " + hint)
				fmt.Fprintln(os.Stderr, result)
			}
		}()
		if *validate || *checkReview != "" || *checkState != "" || scanMode != "" || decisions || reviewFeedback || reviewCompletion || reviewStop || planRejections || attemptSettings || *health || flags.NArg() != 0 {
			return errors.New("conflicting doctor flags")
		}
	}
	if scanMode != "" {
		if flags.NFlag() != 1 || flags.NArg() != 0 {
			return errors.New("conflicting scan receipt check flags")
		}
		failure = observability.StateInvalid
		return pilot.CheckScanReceipts(scanMode, os.Stdin)
	}
	if decisions {
		if flags.NFlag() != 1 || flags.NArg() != 0 {
			return errors.New("conflicting review decision check flags")
		}
		failure = observability.StateInvalid
		return pilot.CheckReviewDecisions("live", os.Stdin)
	}
	if reviewFeedback {
		if flags.NFlag() != 1 || flags.NArg() != 0 {
			return errors.New("conflicting review feedback check flags")
		}
		failure = observability.StateInvalid
		return pilot.CheckReviewFeedback("live", os.Stdin)
	}
	if reviewCompletion {
		if flags.NFlag() != 1 || flags.NArg() != 0 {
			return errors.New("conflicting review completion check flags")
		}
		failure = observability.StateInvalid
		return pilot.CheckReviewCompletion("live", os.Stdin)
	}
	if reviewStop {
		if flags.NFlag() != 1 || flags.NArg() != 0 {
			return errors.New("conflicting review stop check flags")
		}
		failure = observability.StateInvalid
		return pilot.CheckReviewStop("live", os.Stdin)
	}
	if planRejections {
		if flags.NFlag() != 1 || flags.NArg() != 0 {
			return errors.New("conflicting planning rejection check flags")
		}
		failure = observability.StateInvalid
		return pilot.CheckPlanRejections("live", os.Stdin)
	}
	if attemptSettings {
		if flags.NFlag() != 1 || flags.NArg() != 0 {
			return errors.New("conflicting dispatch settings check flags")
		}
		failure = observability.StateInvalid
		return pilot.CheckAttemptSettings("live", os.Stdin)
	}
	if *checkReview != "" {
		failure = observability.StateInvalid
		return pilot.CheckRestoreReview(*checkReview, os.Stdin)
	}
	if *checkState != "" {
		failure = observability.StateInvalid
		return pilot.CheckState(*checkState, os.Stdin)
	}
	if *health {
		failure = observability.HealthFailed
		return healthcheck()
	}
	failure = observability.ConfigFailed
	hint = "check config.json syntax, mode and read permissions for the container user (UID 10001)"
	// Secret references must be structurally valid before they are read.
	// Early validation errors may quote an untrusted configuration value.
	c, err := pilot.ReadConfig(config)
	if err != nil {
		return errors.New("invalid deployment configuration")
	}
	if *addr != "" {
		c.Listen = *addr
	}
	if *data != "" {
		c.Data = *data
	}
	if err = c.Validate(); err != nil {
		return errors.New("invalid deployment configuration")
	}
	if *validate {
		if settingsBase != "" {
			changed, err := c.SettingsBaseChanged(settingsBase)
			if err != nil || *socket != "" && c.Mode != "live" {
				return errors.New("invalid settings base check")
			}
			if changed {
				if _, err := fmt.Fprintln(os.Stdout, "FORGEPILOT_SETTINGS_BASE_CHANGED_V1"); err != nil {
					return errors.New("cannot report settings base check")
				}
			}
		}
		observability.Record(observability.ConfigChecked)
		return nil
	}
	failure = observability.CredentialsInvalid
	hint = "set FORGEPILOT_TOKEN (at least 24 bytes) or one readable FORGEPILOT_TOKEN_FILE, never both"
	token, err := secret("FORGEPILOT_TOKEN")
	if err != nil {
		return err
	}
	// Browser Fetch headers are byte strings. Non-ASCII input may be
	// rejected or arrive as bytes different from the server's UTF-8 token.
	if strings.IndexFunc(token, func(r rune) bool { return r < ' ' || r > '~' }) >= 0 {
		hint = "use printable ASCII for FORGEPILOT_TOKEN or its file"
		return errors.New(hint)
	}
	host, _, _ := net.SplitHostPort(c.Listen)
	if (*doctor || c.Mode == "live" || !pilot.IsLocal(host)) && len(token) < 24 {
		return errors.New("set FORGEPILOT_TOKEN (at least 24 bytes) for live or non-loopback listeners")
	}
	gh := &forge.Client{}
	var hookSecret string
	ai := &agent.Client{}
	var sidecar *runner.Client
	var remote pilot.Tester
	if *socket != "" {
		hint = "a dedicated runner requires a live configuration"
		if c.Mode != "live" {
			failure = observability.ConfigFailed
			return errors.New("-runner-socket requires live configuration")
		}
		sidecar = runner.NewClient(*socket)
		remote = sidecar.Test
	}
	if c.Mode == "live" {
		hint = "check the GitHub token or App identifiers and the readable private key file"
		gh.Token, err = secret("FORGEPILOT_GITHUB_TOKEN")
		if err != nil {
			return err
		}
		if gh.Token != "" {
			// Compose exports the unused App variables as empty strings.
			// Do not silently prefer a PAT over any configured App input.
			for _, name := range []string{"FORGEPILOT_APP_ID", "FORGEPILOT_INSTALLATION_ID", "FORGEPILOT_PRIVATE_KEY_FILE"} {
				if strings.TrimSpace(os.Getenv(name)) != "" {
					hint = "configure a GitHub token or a GitHub App, never both"
					return errors.New(hint)
				}
			}
		} else {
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
			if *doctor {
				if err := gh.CheckInstallation(); err != nil {
					return err
				}
			}
		}
		hint = "check the primary model key and any mounted key file"
		modelKey, err := secret("FORGEPILOT_MODEL_KEY")
		if err != nil {
			return err
		}
		hint = "use a dedicated webhook secret and check the mounted secret file"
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
			hint = "install the local Docker client or configure -runner-socket"
			if _, err = exec.LookPath("docker"); err != nil {
				failure = observability.RuntimeUnavailable
				return fmt.Errorf("live testing requires Docker or -runner-socket: %w", err)
			}
		}
	}
	hint = "check provider keys and additional keys, including access to mounted secret files"
	keys, err := providerSecrets(c, "/run/secrets/forgepilot")
	if err != nil {
		return errors.New("invalid model provider credentials")
	}
	pools, err := modelKeyPools(c, "/run/secrets/forgepilot", ai.APIKey, keys)
	if err != nil {
		return errors.New("invalid model provider credentials")
	}
	if *doctor {
		hint = "remove credentials from ordinary configuration fields"
		if err := pilot.CheckDeployment(c, ai, keys, pools); err != nil {
			return err
		}
		if c.Mode == "live" && sidecar == nil {
			failure = observability.RuntimeUnavailable
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := runner.Doctor(ctx, c); err != nil {
				hint = runner.DeploymentHint(err)
				if hint == "" {
					hint = "check local Docker configuration"
				}
				return err
			}
		}
		fmt.Println("Control preflight passed. No state, GitHub or model APIs were accessed.")
		return nil
	}
	failure = observability.OpenFailed
	test := deploymentTester(c, c.Sandbox.Test, remote)
	e, err := pilot.OpenWithProviderKeys(c, gh, ai, test, keys, pools)
	if err != nil {
		if errors.Is(err, pilot.ErrConfigCredential) {
			failure = observability.CredentialsInvalid
		}
		return err
	}
	defer e.Close()
	if hookSecret != "" {
		e.EnableWebhooks()
	}
	if sidecar != nil {
		e.SetRunnerProbe(sidecar.Ping)
	} else if c.Mode == "live" {
		e.SetLocalDockerProbe(func(ctx context.Context) error { return runner.CheckDeployment(ctx, c) })
	}
	failure = observability.ListenFailed
	listener, err := net.Listen("tcp", c.Listen)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	failure = observability.ServiceFailed
	srv := &http.Server{
		Handler: web.Handler(e, token, hookSecret), ErrorLog: observability.Current().HTTPErrorLog(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 60 * time.Second, WriteTimeout: 4 * time.Minute, MaxHeaderBytes: 16384,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(listener) }()
	observability.Record(observability.Starting)
	select {
	case <-ctx.Done():
	case err = <-failed:
		cancel()
	}
	// BaseContext has been cancelled. Keep the state lock until both HTTP
	// handlers (including paid planning calls) and workers have settled.
	// A supervisor may still kill a wedged process after its grace period.
	shutdown := srv.Shutdown(context.Background())
	<-done
	if shutdown != nil {
		return shutdown
	}
	if err == nil || errors.Is(err, http.ErrServerClosed) {
		observability.Record(observability.Stopped)
		return nil
	}
	return err
}

// Freeze the same capacity as the runner before restoring online settings.
// Wait locally so normal contention does not turn into a busy sidecar
// response and an unnecessary new attempt at generating the patch.
func deploymentTester(c pilot.Config, local, remote pilot.Tester) pilot.Tester {
	if c.Mode != "live" {
		return local
	}
	if remote != nil {
		local = remote
	}
	return limitTests(local, c.TestSlots())
}

func limitTests(test pilot.Tester, limit int) pilot.Tester {
	slots := make(chan struct{}, limit)
	return func(ctx context.Context, image string, cmd []string, files map[string]string) (string, error) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			if err := ctx.Err(); err != nil {
				return "", err
			}
			return test(ctx, image, cmd, files)
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}
