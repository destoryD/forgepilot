package pilot

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forgepilot/internal/agent"
)

// A separate catalog reader can move the shared pool more than once while
// the provider center's response is still in flight, or after it is saved.
func TestProviderCatalogReturningKey(t *testing.T) {
	for _, tc := range []struct {
		name     string
		inFlight bool
		rotate   int
	}{
		{"after-check", false, 2},
		{"while-reading", true, 2},
		{"late-response-promotes-original", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			e := providerEngine(t, func(r *http.Request) (*http.Response, error) {
				n := calls.Add(1)
				if n == 1 {
					close(started)
					select {
					case <-release:
						return catalogResponse(200, `{"data":[{"id":"writer"}]}`), nil
					case <-r.Context().Done():
						return nil, r.Context().Err()
					}
				}
				if n == 2 || n == 4 && tc.rotate == 2 {
					return catalogResponse(401, ""), nil
				}
				return catalogResponse(200, `{"data":[{"id":"reviewer"}]}`), nil
			})
			e.cfg.Model, e.cfg.Reviewer = "writer", "reviewer"
			e.SetProviderPools(map[string]*agent.KeyPool{"default": mustModelPool(t, "private-first", "private-next")})
			done := make(chan error, 1)
			go func() {
				_, err := e.CheckProvider(t.Context(), "default")
				done <- err
			}()
			select {
			case <-started:
			case err := <-done:
				t.Fatal("initial request not sent", err)
			}
			finish := func() {
				close(release)
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			if !tc.inFlight {
				finish()
				if matched := e.ProviderOverview().Providers[0].Bindings[0].Matched; matched == nil || !*matched {
					t.Fatal("missing initial match")
				}
			}
			for range tc.rotate {
				if ids, err := e.ModelCatalog(t.Context(), ""); err != nil || !slices.Equal(ids, []string{"reviewer"}) {
					t.Fatal("independent catalog read failed", err)
				}
			}
			if tc.inFlight {
				finish()
			}
			got := e.ProviderOverview().Providers[0]
			if got.LastCheck == nil || !got.LastCheck.Stale || got.LastCheck.KeyNumber != 1 || got.Keys.Preferred != 1 ||
				got.Bindings[0].Matched != nil || got.Bindings[1].Matched != nil {
				t.Fatal("same key number revived a catalog from a previous preference")
			}
			raw, err := json.Marshal(got)
			if err != nil || !strings.Contains(string(raw), `"stale":true`) {
				t.Fatal("stale evidence not marked in API", err)
			}
			requirePrivateOverview(t, got, `"matched"`, "generation", "Generation")
			// A new check under the current preference can confirm a different model.
			check := e.providerChecks["default"]
			check.until = time.Time{}
			e.providerChecks["default"] = check
			fresh, err := e.CheckProvider(t.Context(), "default")
			if err != nil || fresh.LastCheck == nil || fresh.LastCheck.Stale || fresh.Bindings[0].Matched == nil || *fresh.Bindings[0].Matched ||
				fresh.Bindings[1].Matched == nil || !*fresh.Bindings[1].Matched {
				t.Fatal("fresh catalog did not replace stale matches", err)
			}
			requirePrivateOverview(t, fresh, `"stale"`, "generation", "Generation")
		})
	}
}
