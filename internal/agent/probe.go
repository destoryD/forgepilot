package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// ProbeModels is an optional catalog lookup. It never sends a chat prompt,
// follows redirects or includes provider response bodies in diagnostics.
func (c *Client) ProbeModels(ctx context.Context) (bool, error) {
	if _, err := endpoint(c.BaseURL); err != nil {
		return false, err
	}
	u, err := url.JoinPath(c.BaseURL, "models")
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, err
	}
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	client := http.Client{}
	if c.HTTPClient != nil {
		client = *c.HTTPClient
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 || resp.StatusCode == 405 {
		return false, nil
	}
	if resp.StatusCode != 200 {
		return false, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var items struct{ Data []struct{ ID string } }
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&items); err != nil {
		return false, nil
	}
	writer, reviewer := false, c.ReviewModel == ""
	for _, item := range items.Data {
		writer = writer || item.ID == c.Model
		reviewer = reviewer || item.ID == c.ReviewModel
	}
	return writer && reviewer, nil
}
