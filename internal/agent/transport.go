package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// The host and API version come only from deployment. A protocol can append a
// route or pagination arguments, never a second origin or arbitrary next URL.
func endpoint(base string) (*url.URL, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, fmt.Errorf("invalid model base URL")
	}
	local := net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost"
	if u.Scheme != "https" && !(local && u.Scheme == "http") {
		return nil, fmt.Errorf("model endpoint requires HTTPS outside loopback")
	}
	return u, nil
}

type statusError int

func (e statusError) Error() string { return fmt.Sprintf("model returned HTTP %d", int(e)) }

var (
	errTransport = errors.New("model network request failed")
	errTooLarge  = errors.New("model response exceeds size limit")
)

// IsTransient helps the caller apply its own retry budget without retrying
// invalid prompts, model refusals or caller cancellations.
func IsTransient(err error) bool {
	var status statusError
	if errors.As(err, &status) {
		return status == 408 || status == 429 || status >= 500 && status < 600
	}
	return errors.Is(err, errTransport) || errors.Is(err, context.DeadlineExceeded)
}

func IsAuthError(err error) bool {
	var status statusError
	return errors.As(err, &status) && (status == 401 || status == 403)
}

// Do not surface URLs, pagination tokens, response bodies or transport errors
// containing raw upstream diagnostics in the task log.
func transportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return errTransport
}

func (c *Client) containsKey(s string) bool {
	if c.KeyPool != nil {
		for _, key := range c.KeyPool.keys {
			if strings.Contains(s, key) {
				return true
			}
		}
	}
	return c.APIKey != "" && (s == c.APIKey || (len(c.APIKey) >= 8 && strings.Contains(s, c.APIKey)))
}

func (c *Client) send(ctx context.Context, wire protocolAdapter, path string, query url.Values, body []byte, limit int64, key string) ([]byte, error) {
	base, err := endpoint(c.BaseURL)
	if err != nil {
		return nil, err
	}
	target := base.JoinPath(path)
	target.RawQuery = query.Encode()
	method := http.MethodGet
	var data io.Reader
	if body != nil {
		method = http.MethodPost
		data = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), data)
	if err != nil {
		return nil, errors.New("invalid model request")
	}
	wire.authorize(req.Header, key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := http.Client{}
	if c.HTTPClient != nil {
		client = *c.HTTPClient
	}
	// Redirects can leak private source and custom authentication headers.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, transportError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, statusError(resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, transportError(ctx, err)
	}
	if int64(len(b)) > limit {
		return nil, errTooLarge
	}
	return b, nil
}
