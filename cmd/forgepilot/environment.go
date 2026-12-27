package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Container secrets can be mounted as files to avoid publishing their values
// in inspect output. A misconfigured deployment must never fall back silently.
func secret(name string) (string, error) {
	value, file := os.Getenv(name), os.Getenv(name+"_FILE")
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
