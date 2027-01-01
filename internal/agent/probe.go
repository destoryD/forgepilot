package agent

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const catalogIDLimit = 4096

// Sentinels keep unsuccessful and empty responses out of KeyPool's success
// path. Only explicit 401/403/429 responses can trigger another credential.
var (
	errUnsupportedCatalog = errors.New("model catalog unavailable")
	errEmptyCatalog       = errors.New("empty model catalog")
	errCatalogIDLimit     = errors.New("model catalog too large")
	errCatalogPageLimit   = errors.New("model catalog page limit exceeded")
)

// CatalogResult contains model IDs, never raw provider diagnostics or cursors.
// Supported means that the server returned a recognizable model list, even
// if empty. When Limited, only positive matches are meaningful. KeyNumber
// identifies the credential used for this result, independent of concurrent
// changes to the preferred key. Zero means anonymous or no request.
type CatalogResult struct {
	IDs           []string
	OutputLimits  map[string]int
	Supported     bool
	Limited       bool
	KeyNumber     int
	KeyGeneration uint64 `json:"-"`
}

// ProbeModels is an optional catalog lookup. It never sends a chat prompt,
// follows redirects or includes provider response bodies in diagnostics.
func (c *Client) ProbeModels(ctx context.Context) (bool, error) {
	ids, err := c.Catalog(ctx)
	return slices.Contains(ids, ModelID(c.Protocol, c.Model)) &&
		(c.ReviewModel == "" || slices.Contains(ids, ModelID(c.Protocol, c.ReviewModel))), err
}

// Catalog retains its legacy contract: missing, malformed and oversized
// responses return nil, nil. Page/count limit errors discard partial IDs.
func (c *Client) Catalog(ctx context.Context) ([]string, error) {
	result, err := c.CatalogDetails(ctx)
	return result.IDs, err
}

// CatalogDetails uses the same all-or-nothing page and row caps as Catalog.
// Output limits exist only for accepted SDK aliases in this exact lookup.
func (c *Client) CatalogDetails(ctx context.Context) (CatalogResult, error) {
	result, err := c.inspectCatalog(ctx)
	if err != nil {
		return CatalogResult{}, err
	}
	return result, nil
}

// InspectCatalog performs GETs only. All credentials and pages share the
// same eight-second deadline. A valid prefix at a page or row limit remains
// useful; a malformed page, invalid cursor or failed request invalidates it.
func (c *Client) InspectCatalog(ctx context.Context) (CatalogResult, error) {
	result, err := c.inspectCatalog(ctx)
	if err == errCatalogPageLimit || err == errCatalogIDLimit {
		return result, nil
	}
	return result, err
}

func (c *Client) inspectCatalog(ctx context.Context) (CatalogResult, error) {
	var result CatalogResult
	if c == nil {
		return result, errors.New("model client unavailable")
	}
	wire, err := adapter(c.Protocol)
	if err != nil {
		return result, err
	}
	if _, err = endpoint(c.BaseURL); err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var generation uint64
	_, err = c.withKey(ctx, Profile{}, &generation, func(key string) error {
		// A provider cursor can be scoped to one credential. A changed
		// key restarts the entire lookup, including the completeness flag.
		result = CatalogResult{IDs: []string{}}
		if c.KeyPool != nil {
			result.KeyNumber = slices.Index(c.KeyPool.keys, key) + 1
		} else if key != "" {
			result.KeyNumber = 1
		}
		return c.catalogWithKey(ctx, wire, key, &result)
	})
	result.KeyGeneration = generation
	switch err {
	case nil, errEmptyCatalog:
		err = nil
	case errCatalogIDLimit, errCatalogPageLimit:
		result.Limited = true
	case errUnsupportedCatalog:
		return CatalogResult{KeyNumber: result.KeyNumber}, nil
	default:
		return CatalogResult{KeyNumber: result.KeyNumber}, err
	}
	result.Supported = true
	slices.Sort(result.IDs)
	result.IDs = slices.Compact(result.IDs)
	return result, err
}

func (c *Client) catalogWithKey(ctx context.Context, wire protocolAdapter, key string, result *CatalogResult) error {
	cursor := ""
	visited := map[string]bool{}
	for range 8 {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := c.send(ctx, wire, "models", wire.catalogQuery(cursor), nil, 2<<20, key)
		if errors.Is(err, statusError(http.StatusNotFound)) || errors.Is(err, statusError(http.StatusMethodNotAllowed)) || errors.Is(err, errTooLarge) {
			return errUnsupportedCatalog
		}
		if err != nil {
			return err
		}
		page, ok := decodeCatalogPage(c.Protocol, b)
		if err := ctx.Err(); err != nil {
			return err
		}
		if !ok {
			return errUnsupportedCatalog
		}
		result.Limited = result.Limited || page.limited
		for _, id := range page.ids {
			if id == "" || !validName(id) || c.containsKey(id) || SensitivePrompt(id) ||
				c.Protocol == ProtocolAgentSDK && !sdkAlias.MatchString(id) {
				result.Limited = true
				continue
			}
			if len(result.IDs) == catalogIDLimit {
				return errCatalogIDLimit
			}
			result.IDs = append(result.IDs, id)
			if limit := page.limits[id]; limit > 0 {
				if result.OutputLimits == nil {
					result.OutputLimits = make(map[string]int)
				}
				result.OutputLimits[id] = limit
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if page.overflow {
			return errCatalogIDLimit
		}
		next := page.next
		if next == "" {
			if len(result.IDs) == 0 {
				return errEmptyCatalog
			}
			return nil
		}
		if len(next) > 4096 || visited[next] || c.containsKey(next) || SensitivePrompt(next) ||
			strings.Contains(next, "://") || strings.IndexFunc(next, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == utf8.RuneError
		}) >= 0 {
			return errors.New("invalid model catalog cursor")
		}
		visited[next] = true
		cursor = next
	}
	return errCatalogPageLimit
}
