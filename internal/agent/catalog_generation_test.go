package agent

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestInspectCatalogGenerationAtSelection(t *testing.T) {
	for _, tc := range []struct {
		name      string
		promoteAt int
		stale     bool
	}{
		{"own-promotion", 0, false},
		{"rotation-before-second-selection", 1, false},
		{"rotation-during-second-read", 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c *Client
			var n int
			c = pooledClient(t, func(r *http.Request) (*http.Response, error) {
				n++
				if n == tc.promoteAt {
					// Another request promotes the second key at this exact point.
					c.KeyPool.observe(1, nil, false)
				}
				if n == 1 {
					return poolReply(401, "")
				}
				return poolReply(200, `{"data":[{"id":"writer"}]}`)
			})
			result, err := c.InspectCatalog(t.Context())
			health, generation := c.KeyPool.HealthWithGeneration()
			if err != nil || n != 2 || health.Preferred != 2 || result.KeyNumber != 2 || !result.Supported ||
				(result.KeyGeneration != generation) != tc.stale {
				t.Fatal("catalog generation did not follow the winning request", err)
			}
			raw, err := json.Marshal(result)
			if err != nil || strings.Contains(strings.ToLower(string(raw)), "generation") {
				t.Fatal("process-local generation serialized")
			}
		})
	}
}

func TestInspectCatalogGenerationIgnoresUnsuccessfulSwitches(t *testing.T) {
	reject := false
	c := pooledClient(t, func(r *http.Request) (*http.Response, error) {
		if reject {
			return poolReply(401, "")
		}
		return poolReply(200, `{"data":[{"id":"writer"}],"has_more":true}`)
	})
	got, err := c.InspectCatalog(t.Context())
	if err != nil || !got.Limited || got.KeyNumber != 1 {
		t.Fatal("expected a partial first catalog", err)
	}
	reject = true
	if _, err := c.InspectCatalog(t.Context()); err == nil {
		t.Fatal("both rejected credentials should fail")
	}
	reject = false
	again, err := c.InspectCatalog(t.Context())
	h, generation := c.KeyPool.HealthWithGeneration()
	if err != nil || h.Switches != 1 || h.Preferred != 1 || h.Rejected != 2 ||
		generation != got.KeyGeneration || generation != again.KeyGeneration {
		t.Fatal("failed rotation or same-key success changed the preference", err)
	}
}
