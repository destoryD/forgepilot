// Package forge is ForgePilot's GitHub REST boundary. It never executes a
// checkout and never passes GitHub credentials into a worker environment.
package forge

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Client may be shared by workers. Do not copy or mutate it after first use.
// Use either Token or all three GitHub App credentials (PrivateKey is PEM).
type Client struct {
	BaseURL, Token, AppID, InstallationID, PrivateKey string
	transport                                         http.RoundTripper
	mu                                                sync.Mutex
	cached                                            string
	expires                                           time.Time
	limits                                            rateWindow
}

var (
	notFound     = errors.New("GitHub resource not found or inaccessible")
	unauthorized = errors.New("GitHub rejected credentials (HTTP 401)")
	repository   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_.-]+$`)
	branchName   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]*$`)
	objectID     = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

func validRepo(s string) bool {
	_, name, _ := strings.Cut(s, "/")
	return repository.MatchString(s) && name != "." && name != ".."
}

func validBranch(s string) bool {
	if len(s) > 255 || !branchName.MatchString(s) || strings.Contains(s, "..") || strings.HasSuffix(s, ".") {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if part == "" || part[0] == '.' || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func (c *Client) jwt(now time.Time) (string, error) {
	block, _ := pem.Decode([]byte(c.PrivateKey))
	if block == nil {
		return "", errors.New("invalid GitHub App PEM")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		p, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return "", errors.New("invalid GitHub App private key")
		}
		var ok bool
		key, ok = p.(*rsa.PrivateKey)
		if !ok {
			return "", errors.New("GitHub App requires an RSA key")
		}
	}
	claims, _ := json.Marshal(map[string]any{"iss": c.AppID, "iat": now.Unix() - 60, "exp": now.Unix() + 540})
	b64 := base64.RawURLEncoding.EncodeToString
	payload := b64([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + b64(claims)
	sum := sha256.Sum256([]byte(payload))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return payload + "." + b64(sig), nil
}

// CheckInstallation verifies local App fields and a signing operation. It
// never requests a token, nor does it return the signed assertion.
func (c *Client) CheckInstallation() error {
	if c.AppID == "" || strings.TrimSpace(c.AppID) != c.AppID || strings.ContainsAny(c.AppID, "\x00\r\n") ||
		c.InstallationID == "" || strings.Trim(c.InstallationID, "0123456789") != "" || strings.Trim(c.InstallationID, "0") == "" {
		return errors.New("invalid GitHub App configuration")
	}
	_, err := c.jwt(time.Now())
	return err
}

func (c *Client) credential(ctx context.Context) (string, error) {
	if c.Token != "" {
		return c.Token, nil
	}
	if c.AppID == "" || c.InstallationID == "" || strings.Trim(c.InstallationID, "0123456789") != "" {
		return "", errors.New("GitHub token or App credentials required")
	}
	// Release the token lock before any notification, even on failure.
	var notice rateNotice
	defer notice.notify()
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.cached != "" && c.expires.After(now.Add(2*time.Minute)) {
		return c.cached, nil
	}
	jwt, err := c.jwt(now)
	if err != nil {
		return "", err
	}
	var reply struct {
		Token   string
		Expires time.Time `json:"expires_at"`
	}
	if err = c.requestWithNotice(ctx, "POST", "/app/installations/"+c.InstallationID+"/access_tokens", jwt, struct{}{}, &reply, &notice); err != nil {
		return "", err
	}
	if reply.Token == "" || !reply.Expires.After(now) {
		return "", errors.New("invalid GitHub installation token response")
	}
	c.cached, c.expires = reply.Token, reply.Expires
	return c.cached, nil
}

func (c *Client) api(ctx context.Context, method, path string, body, dst any) error {
	return c.apiWithRetry(ctx, method, path, body, dst, true)
}

func (c *Client) apiWithRetry(ctx context.Context, method, path string, body, dst any, retryRead bool) error {
	for attempt := 0; ; attempt++ {
		token, err := c.credential(ctx)
		if err != nil {
			return err
		}
		err = c.request(ctx, method, path, token, body, dst)
		if !errors.Is(err, unauthorized) || c.Token != "" {
			return err
		}
		// An installation token can be revoked before its advertised expiry.
		// Don't discard a concurrent worker's newer token or replay a write.
		c.mu.Lock()
		if c.cached == token {
			c.cached = ""
		}
		c.mu.Unlock()
		if !retryRead || attempt != 0 || method != http.MethodGet || ctx.Err() != nil {
			return err
		}
	}
}

type apiStatusError struct {
	method, path string
	code         int
}

func (e *apiStatusError) Error() string {
	return fmt.Sprintf("GitHub %s %s returned HTTP %d", e.method, e.path, e.code)
}

const maxArchive = 50 << 20

func (c *Client) request(ctx context.Context, method, path, token string, body, dst any) error {
	var notice rateNotice
	defer notice.notify()
	return c.requestWithNotice(ctx, method, path, token, body, dst, &notice)
}

func (c *Client) requestWithNotice(ctx context.Context, method, path, token string, body, dst any, notice *rateNotice) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.RateLimit(); err != nil {
		return err
	}
	root := strings.TrimRight(c.BaseURL, "/")
	if root == "" {
		root = "https://api.github.com"
	}
	u, err := url.Parse(root)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return errors.New("invalid GitHub API base URL")
	}
	var data io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		data = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, root+path, data)
	if err != nil {
		return errors.New("invalid GitHub request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "forgepilot")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	archive, download := dst.(*[]byte)
	client := http.Client{Transport: c.transport, Timeout: 90 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		// Only zipballs redirect. Codeload URLs are signed and need no credentials.
		if !download || len(via) != 1 || r.URL.Scheme != "https" || r.URL.Host != "codeload.github.com" || r.URL.User != nil {
			return http.ErrUseLastResponse
		}
		r.Header.Del("Authorization")
		r.Header.Del("Referer")
		// Do returns only codeload's response. Remember the API deadline
		// even if downloading fails, but defer notification until close.
		*notice, _ = c.observeResponse(r.Response, time.Now(), true)
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		// The error from net/http can include a signed redirect URL.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("GitHub %s transport failed", method)
	}
	defer resp.Body.Close()
	final, err := c.observeLimit(resp, time.Now())
	if final.until.After(notice.until) {
		*notice = final
	}
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return unauthorized
	}
	if resp.StatusCode == 404 {
		return notFound
	}
	if resp.StatusCode/100 != 2 {
		return &apiStatusError{method, req.URL.Path, resp.StatusCode}
	}
	if checked, ok := dst.(interface {
		checkResponse(string, *http.Response) error
	}); ok {
		if err := checked.checkResponse(method, resp); err != nil {
			return err
		}
	}
	limit := int64(16 << 20)
	if download {
		limit = maxArchive
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("GitHub %s response read failed", method)
	}
	if int64(len(b)) > limit {
		return errors.New("GitHub response exceeds size limit")
	}
	if download {
		*archive = b
		return nil
	}
	if dst == nil {
		return nil
	}
	if err = json.Unmarshal(b, dst); err != nil {
		return errors.New("invalid GitHub JSON")
	}
	return nil
}

func ValidTarget(repo, branch string) bool { return validRepo(repo) && validBranch(branch) }

// CheckBranch verifies read access without fetching an archive or making any changes.
func (c *Client) CheckBranch(ctx context.Context, repo, branch string) error {
	_, err := c.resolve(ctx, repo, branch)
	return err
}

func (c *Client) resolve(ctx context.Context, repo, branch string) (string, error) {
	if !validRepo(repo) || !validBranch(branch) {
		return "", errors.New("invalid repository or branch")
	}
	var ref struct {
		Ref    string
		Object struct{ SHA, Type string }
	}
	if err := c.api(ctx, "GET", "/repos/"+repo+"/git/ref/heads/"+branch, nil, &ref); err != nil {
		return "", err
	}
	if !objectID.MatchString(ref.Object.SHA) || (ref.Ref != "" && ref.Ref != "refs/heads/"+branch) || (ref.Object.Type != "" && ref.Object.Type != "commit") {
		return "", errors.New("invalid branch object")
	}
	return ref.Object.SHA, nil
}
