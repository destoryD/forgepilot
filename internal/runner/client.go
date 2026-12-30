// Package runner separates the web process from the Docker daemon. The
// sidecar speaks only HTTP over an owner-private Unix domain socket.
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/pilot"
)

const (
	endpoint   = "http://forgepilot.runner"
	maxRequest = 40 << 20
	maxReply   = 128 << 10
)

type job struct {
	Image   string            `json:"image"`
	Command []string          `json:"command"`
	Files   map[string]string `json:"files"`
}

type verdict struct {
	CommandFailed bool   `json:"command_failed,omitempty"`
	Passed        bool   `json:"passed"`
	Output        string `json:"output"`
}

type Client struct{ http *http.Client }

func NewClient(path string) *Client {
	dialer := net.Dialer{Timeout: 3 * time.Second}
	return &Client{http: &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", path)
			},
			DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 8192,
		},
		Timeout:       16 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *Client) Ping(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return transportFailure(err)
	}
	ctx, cancel := context.WithTimeout(ctx, pilot.RunnerProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/healthz", nil)
	if err != nil {
		return err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return transportFailure(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 16))
	if ctx.Err() != nil {
		return transportFailure(ctx.Err())
	}
	if err != nil {
		return transportFailure(err)
	}
	if res.StatusCode != http.StatusOK || string(b) != "ok\n" {
		return &probeError{reason: responseReason(res)}
	}
	return nil
}

// Test matches pilot.Tester. The request contains only snapshot text and the
// configured test pair. Never forward the calling web request's headers.
func (c *Client) Test(ctx context.Context, image string, command []string, files map[string]string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var data bytes.Buffer
	enc := json.NewEncoder(&data)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(job{image, command, files}); err != nil {
		return "", err
	}
	if data.Len() > maxRequest {
		return "", errors.New("runner request exceeds 40 MiB")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/v1/test", &data)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("runner: %w", err)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK, http.StatusUnprocessableEntity:
	case http.StatusForbidden:
		return "", errors.New("runner rejected image or command; check shared config")
	case http.StatusTooManyRequests:
		return "", errors.New("all runner slots are busy")
	case http.StatusRequestEntityTooLarge:
		return "", errors.New("runner request too large")
	case http.StatusGatewayTimeout:
		return "", context.DeadlineExceeded
	default:
		return "", fmt.Errorf("runner returned HTTP %d", res.StatusCode)
	}
	var v verdict
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxReply+1))
	if err != nil || len(raw) > maxReply || json.Unmarshal(raw, &v) != nil || v.Passed != (res.StatusCode == http.StatusOK) || v.Passed && v.CommandFailed {
		return "", errors.New("invalid runner response")
	}
	if !v.Passed {
		// Old sidecars return 422 for both test and infrastructure errors.
		// Require an explicit command outcome before counting a failure.
		if v.CommandFailed {
			return v.Output, agent.ErrTestFailed
		}
		return v.Output, errors.New("Docker test failed")
	}
	return v.Output, nil
}
