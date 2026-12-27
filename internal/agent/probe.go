package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
)

// ProbeModels is an optional catalog lookup. It never sends a chat prompt,
// follows redirects or includes provider response bodies in diagnostics.
func (c *Client) ProbeModels(ctx context.Context) (bool, error) {
	ids, err := c.Catalog(ctx)
	return slices.Contains(ids, c.Model) && (c.ReviewModel == "" || slices.Contains(ids, c.ReviewModel)), err
}

func (c *Client) Catalog(ctx context.Context) ([]string, error) {
	if _, err := endpoint(c.BaseURL); err != nil {
		return nil, err
	}
	u, err := url.JoinPath(c.BaseURL, "models")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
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
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 || resp.StatusCode == 405 {
		return nil, nil
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var items struct{ Data []struct{ ID string } }
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&items); err != nil {
		return nil, nil
	}
	ids := []string{}
	for _, item := range items.Data {
		if item.ID != "" && validName(item.ID) && item.ID != c.APIKey {
			ids = append(ids, item.ID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}
