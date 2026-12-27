package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"forgepilot/internal/pilot"
)

// Container secrets can be mounted as files to avoid publishing their values
// in inspect output. A misconfigured deployment must never fall back silently.
func secret(name string) (string, error) {
	return readSecret(name, "")
}

func readSecret(name, fallback string) (string, error) {
	value, file := os.Getenv(name), os.Getenv(name+"_FILE")
	if value == "" && file == "" {
		file = fallback
	}
	if file != "" {
		if value != "" {
			return "", fmt.Errorf("set either %s or %s_FILE, not both", name, name)
		}
		f, err := os.Open(file)
		if err != nil {
			return "", fmt.Errorf("read %s_FILE: %w", name, err)
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, 65537))
		if err != nil {
			return "", err
		}
		if len(b) > 65536 {
			return "", fmt.Errorf("%s_FILE exceeds 64 KiB", name)
		}
		value = strings.TrimRight(string(b), "\r\n")
		if value == "" {
			return "", fmt.Errorf("%s_FILE is empty", name)
		}
	}
	if strings.TrimSpace(value) != value || strings.ContainsAny(value, "\x00\r\n") {
		return "", fmt.Errorf("invalid whitespace or line break in %s", name)
	}
	return value, nil
}

func providerSecrets(cfg pilot.Config, dir string) (map[string]string, error) {
	keys := map[string]string{}
	if cfg.Mode != "live" {
		return keys, nil
	}
	for _, p := range cfg.Providers {
		if p.Anonymous {
			continue
		}
		key, err := readSecret("FORGEPILOT_PROVIDER_"+strings.ToUpper(p.ID)+"_KEY", filepath.Join(dir, "provider-"+p.ID))
		if err != nil {
			return nil, fmt.Errorf("provider %s: %w", p.ID, err)
		}
		if key == "" {
			return nil, fmt.Errorf("missing API key for provider %s", p.ID)
		}
		keys[p.ID] = key
	}
	return keys, nil
}

// The image uses a fixed internal port, independent of the published host port.
func healthcheck() error {
	client := http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get("http://127.0.0.1:8080/readyz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("ForgePilot is not ready")
	}
	return nil
}
