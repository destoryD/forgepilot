package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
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

// A generation may have been billed even though no usable reply arrived.
// Retain only a sanitized cause for errors.Is, never the URL or I/O detail.
type uncertainResultError struct{ cause error }

func (e *uncertainResultError) Error() string {
	return "model request sent, result unknown (" + e.cause.Error() + ")"
}
func (e *uncertainResultError) Unwrap() error { return e.cause }

// UncertainResult also recognizes wrapped and joined advisor errors. A
// completed request write is evidence of potential billing, not proof of it.
func UncertainResult(err error) bool {
	var unknown *uncertainResultError
	return errors.As(err, &unknown)
}

// IsTransient helps the caller apply its own retry budget without retrying
// invalid prompts, model refusals or caller cancellations.
func IsTransient(err error) bool {
	if UncertainResult(err) {
		return false
	}
	var status statusError
	if errors.As(err, &status) {
		return status == 408 || status == 429 || status >= 500 && status < 600
	}
	return errors.Is(err, errTransport) || errors.Is(err, context.DeadlineExceeded)
}

// IsRequestFailure identifies transport and HTTP failures before the caller
// has a patch to evaluate. Unlike IsTransient, it grants no permission to
// retry or switch models. A lost response still requires reconciliation.
func IsRequestFailure(err error) bool {
	var status statusError
	return errors.As(err, &status) || errors.Is(err, errTransport) ||
		errors.Is(err, context.DeadlineExceeded) || UncertainResult(err)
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

// ContainsCredential checks labels for the active key or a rotation key
// without exposing any of the credential values to the caller.
func (c *Client) ContainsCredential(s string) bool { return c.containsKey(s) }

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
	if c.Protocol == ProtocolAgentSDK {
		if err := ValidateSDKKey(key); err != nil {
			return nil, err
		}
	}
	base, err := endpoint(c.BaseURL)
	if err != nil {
		return nil, err
	}
	target := base.JoinPath(path)
	target.RawQuery = query.Encode()
	method := http.MethodGet
	var data io.Reader
	// Scope the trace to this HTTP attempt. In particular, an explicit
	// rejected credential must not mark a later failed dial as sent.
	var wrote atomic.Bool
	if body != nil {
		method = http.MethodPost
		data = bytes.NewReader(body)
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			WroteRequest: func(info httptrace.WroteRequestInfo) {
				if info.Err == nil {
					wrote.Store(true)
				}
			},
		})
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
		cause := transportError(ctx, err)
		if wrote.Load() {
			return nil, &uncertainResultError{cause}
		}
		return nil, cause
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// An error response can still report generation costs. Capture the
		// same bounded envelope as a failed 200 read, without exposing a
		// retryable status to credential rotation or fallback selection.
		if body != nil {
			raw, readErr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
			// A truncated prefix can look like a complete, unbilled
			// rejection. Never meter it or authorize another dispatch.
			if int64(len(raw)) > limit {
				return nil, &uncertainResultError{errTooLarge}
			}
			if c.Protocol == ProtocolAgentSDK {
				if readErr == nil && resp.StatusCode >= 400 && resp.StatusCode < 600 {
					switch _, _, resultErr := wire.answer(raw, promptSpec{}); resultErr {
					case ErrSDKRunFailed:
						// A billed, terminal failure supersedes the HTTP
						// status. Let the normal decoder settle its usage.
						return raw, nil
					case errSDKMeteredUnknown:
						// Keep the result uncertain without losing evidence
						// that the gateway explicitly reported zero output.
						return raw, resultErr
					}
				}
				if readErr != nil || resp.StatusCode < 400 || resp.StatusCode >= 600 || !sdkRejected(raw) {
					return raw, &uncertainResultError{errIncomplete}
				}
				// Earlier gateways reject the new alias syntax with 400.
				// Check the serialized job, not the client's default model:
				// reviews and goal planning can override it independently.
				if resp.StatusCode == http.StatusPreconditionFailed ||
					resp.StatusCode == http.StatusBadRequest && sdkBoundRequest(body) {
					return nil, ErrSDKBindingMismatch
				}
				var cause error = statusError(resp.StatusCode)
				if resp.StatusCode == http.StatusTooManyRequests {
					cause = rejection429(resp.Header.Get("Retry-After"))
				}
				if IsTransient(cause) {
					return nil, &sdkRejection{ErrSDKUnavailable, cause}
				}
				return nil, &sdkRejection{ErrSDKRejected, cause}
			}
			if readErr != nil {
				// As for HTTP 200, a complete envelope can precede a
				// trailing read error. Return bounded bytes for usage only.
				return raw, &uncertainResultError{transportError(ctx, readErr)}
			}
			if len(raw) > 0 {
				_, usage, _ := wire.answer(raw, promptSpec{})
				if usage.Input > 0 || usage.Output > 0 || reportedSubset(wire, raw) {
					return raw, &uncertainResultError{errors.New("model error response reported token usage")}
				}
			}
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			return nil, rejection429(resp.Header.Get("Retry-After"))
		}
		return nil, statusError(resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(b)) > limit {
		cause := errTooLarge
		if err != nil {
			cause = transportError(ctx, err)
		}
		if body == nil {
			return nil, cause
		}
		// A 200 response is sufficient evidence of dispatch even for
		// transports without trace support. Return bounded bytes only so
		// callers can retain usage, never to act on generation output.
		if int64(len(b)) > limit {
			b = nil
		}
		return b, &uncertainResultError{cause}
	}
	return b, nil
}
