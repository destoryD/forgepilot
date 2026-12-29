package agent

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"
)

// ProbeModels is an optional catalog lookup. It never sends a chat prompt,
// follows redirects or includes provider response bodies in diagnostics.
func (c *Client) ProbeModels(ctx context.Context) (bool, error) {
	ids, err := c.Catalog(ctx)
	return slices.Contains(ids, ModelID(c.Protocol, c.Model)) &&
		(c.ReviewModel == "" || slices.Contains(ids, ModelID(c.Protocol, c.ReviewModel))), err
}

// Catalog bounds the complete lookup, including opaque pagination cursors.
// A missing or malformed catalog can still be used with manual model IDs.
func (c *Client) Catalog(ctx context.Context) ([]string, error) {
	wire, err := adapter(c.Protocol)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var result []string
	err = c.withKey(ctx, func(key string) error {
		var requestErr error
		// A provider cursor can be scoped to one credential. A changed
		// key restarts the entire lookup with an empty cursor.
		result, requestErr = c.catalogWithKey(ctx, wire, key)
		return requestErr
	})
	return result, err
}

func (c *Client) catalogWithKey(ctx context.Context, wire protocolAdapter, key string) ([]string, error) {
	ids := []string{}
	cursor := ""
	visited := map[string]bool{}
	for page := 0; page < 8; page++ {
		b, err := c.send(ctx, wire, "models", wire.catalogQuery(cursor), nil, 2<<20, key)
		if errors.Is(err, statusError(http.StatusNotFound)) || errors.Is(err, statusError(http.StatusMethodNotAllowed)) || errors.Is(err, errTooLarge) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		items, next, ok := wire.catalogPage(b)
		if !ok {
			return nil, nil
		}
		for _, id := range items {
			if id != "" && validName(id) && !c.containsKey(id) {
				ids = append(ids, id)
				if len(ids) > 4096 {
					return nil, errors.New("model catalog too large")
				}
			}
		}
		if next == "" {
			slices.Sort(ids)
			return slices.Compact(ids), nil
		}
		if len(next) > 4096 || visited[next] || c.containsKey(next) {
			return nil, errors.New("invalid model catalog cursor")
		}
		visited[next] = true
		cursor = next
	}
	return nil, errors.New("model catalog page limit exceeded")
}
