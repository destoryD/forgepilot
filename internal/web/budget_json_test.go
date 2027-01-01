package web

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestBudgetJSONWizardAndSettings(t *testing.T) {
	cfg, err := pilot.ReadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := Handler(e, "secret")
	post := func(path, body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer secret")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s returned %d, want %d: %s", path, w.Code, want, w.Body.String())
		}
	}
	const wizard = `{"mode":"live","model_endpoint":"https://example.invalid/v1","model":"test","input_per_million_usd":1,"output_per_million_usd":1,
        "repositories":[{"name":"demo/checkout","base":"main","paths":["src/"],"test_image":"demo","test_command":["check"],"daily_usd":%s}],
        "daily_usd":%s,"agents":{"main":{"attempt_usd":%s}}}`
	post("config/validate", fmt.Sprintf(wizard, "0e-500", "1", "0.0"), 200)
	post("config/validate", fmt.Sprintf(wizard, "0", "0", "0"), 409)
	base := strings.TrimSuffix(fmt.Sprintf(wizard, "0", "1", "0"), "}")
	route := func(rule string) string { return base + `,"model_routes":[` + rule + `]}` }
	post("v1/config/validate", route(`{"source":"issue","main":{"model":"extra","provider":"","output_per_million_usd":0e-800}}`), 200)
	for _, rule := range []string{
		`{"source":"issue","repo":null,"main":{"model":"extra"}}`,
		`{"repo":"demo/checkout","source":null,"main":{"model":"extra"}}`,
		`{"source":"issue","main":{"model":"extra","provider":null}}`,
		`{"source":"issue","reviewer":{"model":"extra","cache_write_per_million_usd":1e-999}}`,
	} {
		post("v1/config/validate", route(rule), 400)
	}
	revision := e.Settings(true).Revision
	for _, amount := range []string{"null", "1e-999"} {
		post("config/validate", fmt.Sprintf(wizard, amount, "1", "0"), 400)
		post("config/validate", fmt.Sprintf(wizard, "0", amount, "0"), 400)
		post("config/validate", fmt.Sprintf(wizard, "0", "1", amount), 400)
		for _, values := range []string{
			`{"daily_usd":%s}`,
			`{"agents":{"planner":{"enabled":false,"daily_usd":%s}}}`,
			`{"agents":{"main":{"input_per_million_usd":%s}}}`,
			`{"agents":{"reviewer":{"fallback":{"model":"backup","cache_read_per_million_usd":%s}}}}`,
			`{"model_routes":[{"source":"manual","main":{"model":"extra"},"max_attempt_usd":%s}]}`,
		} {
			post("settings", fmt.Sprintf(`{"revision":"%s","values":%s}`, revision, fmt.Sprintf(values, amount)), 409)
		}
	}
	if e.Settings(true).Revision != revision {
		t.Fatal("validation changed settings")
	}
}
