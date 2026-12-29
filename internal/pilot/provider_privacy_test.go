package pilot

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func TestProviderLabelsHideAddressesAndDisplayControls(t *testing.T) {
	e := &Engine{}
	for _, bad := range []string{"", "//gateway/path", "alias:https://example.invalid", "model\u202eexe", "model\u0000"} {
		if e.providerLabel(bad) != hiddenProviderLabel {
			t.Fatal("unsafe provider label")
		}
	}
	if got := e.visibleModelIDs([]string{"//gateway/path", "org/assistant", "org/\u2066role", "model:v1"}); !slices.Equal(got, []string{"org/assistant", "model:v1"}) {
		t.Fatal("unexpected model picker labels")
	}
}

func TestProviderCatalogCrossPoolFiltering(t *testing.T) {
	const leaked = "hiddenpoolsecret"
	const backup = "hiddenbackupsecret"
	const keyLike = "sk-fixturekeylabel001122"
	var n int
	e := providerEngine(t, func(r *http.Request) (*http.Response, error) {
		n++
		if r.Method != "GET" || r.URL.Host != "example.invalid" || r.Header.Get("Authorization") != "Bearer private-first" {
			t.Fatal("request went to another service")
		}
		return catalogResponse(200, `{"data":[{"id":"writer"},{"id":"private-first"},{"id":"hiddenpoolsecret"},{"id":"suffix-hiddenbackupsecret"},{"id":"sk-fixturekeylabel001122"}]}`), nil
	})
	e.cfg.Providers = []Provider{{ID: leaked, Endpoint: "https://other.invalid/v1"}}
	e.SetProviderKeys(map[string]string{leaked: leaked})
	e.SetProviderPools(map[string]*agent.KeyPool{leaked: mustModelPool(t, leaked, backup)})
	e.cfg.Model, e.cfg.Reviewer = "writer", backup
	forbidden := []string{leaked, backup, keyLike}
	ids, err := e.ModelCatalog(t.Context(), "")
	if err != nil || !slices.Equal(ids, []string{"writer"}) {
		t.Fatal("unsafe picker")
	}
	check, err := e.CheckProvider(t.Context(), "default")
	if err != nil || check.LastCheck == nil || check.LastCheck.ModelCount != 1 || !check.LastCheck.Limited || check.Bindings[0].Matched == nil || !*check.Bindings[0].Matched || check.Bindings[1].Matched != nil {
		t.Fatal("uncertain result lost or attributed")
	}
	requirePrivateOverview(t, check, forbidden...)
	v := e.ProviderOverview()
	requirePrivateOverview(t, v, forbidden...)
	if !v.Providers[1].CheckBlocked || v.Providers[1].ID != hiddenProviderLabel {
		t.Fatal("provider identifier exposed")
	}
	if _, err := e.CheckProvider(t.Context(), leaked); !errors.Is(err, ErrProviderUnknown) {
		t.Fatal("check allowed for redacted id")
	}
	if _, err := e.ModelCatalog(t.Context(), leaked); !errors.Is(err, ErrProviderUnknown) {
		t.Fatal("catalog allowed for redacted id")
	}
	checks, err := e.Diagnose(t.Context())
	if err != nil || n != 3 {
		t.Fatal("unexpected diagnostics request count", err, n)
	}
	for _, check := range checks {
		for _, secret := range append(forbidden, "private-first") {
			if strings.Contains(check.Name+check.Message, secret) {
				t.Fatal("credential in diagnostics")
			}
		}
	}
}

func TestProviderCatalogChangeOfPreferredKey(t *testing.T) {
	var n int
	e := providerEngine(t, func(r *http.Request) (*http.Response, error) {
		n++
		if n == 2 {
			return catalogResponse(401, "ignored"), nil
		}
		if n == 3 && r.Header.Get("Authorization") != "Bearer private-next" {
			t.Fatal("wrong key after explicit rejection")
		}
		return catalogResponse(200, `{"data":[{"id":"writer"}]}`), nil
	})
	e.cfg.Model, e.cfg.Reviewer = "writer", "reviewer"
	e.SetProviderPools(map[string]*agent.KeyPool{"default": mustModelPool(t, "private-first", "private-next")})
	result, err := e.CheckProvider(t.Context(), "default")
	if err != nil || result.LastCheck.KeyNumber != 1 || result.Bindings[0].Matched == nil || !*result.Bindings[0].Matched || result.Bindings[1].Matched == nil || *result.Bindings[1].Matched {
		t.Fatal("initial match")
	}
	if _, err = e.ModelCatalog(t.Context(), ""); err != nil || n != 3 {
		t.Fatal("rotation", err)
	}
	view := e.ProviderOverview().Providers[0]
	if n != 3 || view.LastCheck.KeyNumber != 1 || view.Keys.Preferred != 2 || view.Bindings[0].Matched != nil || view.Bindings[1].Matched != nil {
		t.Fatal("stale catalog results attached to new credential")
	}
}

func TestProviderCatalogPartialOrUnusable(t *testing.T) {
	for _, fixture := range []struct {
		body, status string
		limited      bool
	}{
		{`{"data":[{"id":"writer"}],"has_more":true}`, "ok", true},
		{`{"data":[{"id":"writer"}],"error":{"message":"private-message"}}`, "unsupported", false},
		{`{"data":[{"id":"shadow","id":"writer"}]}`, "unsupported", false},
		{`{"data":[]}`, "ok", false},
	} {
		e := providerEngine(t, func(*http.Request) (*http.Response, error) { return catalogResponse(200, fixture.body), nil })
		e.cfg.Model, e.cfg.Reviewer = "writer", "reviewer"
		p, err := e.CheckProvider(t.Context(), "default")
		if err != nil || p.LastCheck == nil || p.LastCheck.Status != fixture.status || p.LastCheck.Limited != fixture.limited || p.Bindings[1].Matched != nil {
			t.Fatal("catalog inferred missing model")
		}
		if present := p.Bindings[0].Matched; (present != nil) != fixture.limited || present != nil && !*present {
			t.Fatal("unverified positive result")
		}
		requirePrivateOverview(t, p)
	}
}
