package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

func TestKnowledgeAPIRolesAndValidation(t *testing.T) {
	cfg, _ := pilot.ReadConfig("")
	cfg.Data = t.TempDir()
	e, err := pilot.Open(cfg, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	mint := func(role string) string {
		token, _, err := e.MintToken("test "+role, role, 1)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	operator, viewer, approver := mint("operator"), mint("viewer"), mint("approver")
	const root = "admin-test"
	h := Handler(e, root)
	const endpoint = "/api/knowledge"
	const repo = endpoint + "?repo=demo%2Fcheckout"
	const body = `{"repo":"demo/checkout"}`
	for _, tc := range []struct {
		token, url, body string
		code             int
		contains         string
	}{
		{"", repo, "", 401, ""},
		{viewer, repo, "", 403, ""},
		{approver, repo, "", 403, ""},
		{operator, repo, "", 200, `"indexed":false`},
		{operator, endpoint, body, 403, ""},
		{root, endpoint, "", 400, ""},
		{root, repo + "&page=0", "", 400, ""},
		{root, repo + "&q=x&q=y", "", 400, ""},
		{root, repo + "&kind=invalid", "", 409, ""},
		{root, repo + "&hidden=true", "", 400, ""},
		{root, endpoint, `{"repo":"demo/checkout","token":"fake"}`, 400, ""},
		{root, endpoint, `{"repo":"forbidden/other"}`, 409, ""},
		{root, endpoint, body, 200, "索引"},
		{operator, repo + "&q=Paid&kind=files", "", 200, "checkout/status.go"},
		{operator, repo + "&q=private", "", 200, `"file_matches":0`},
		{root, repo + "&q=checkout&page=1", "", 200, `"symbol_count":4`},
	} {
		method := "GET"
		if tc.body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, tc.url, strings.NewReader(tc.body))
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.contains) {
			t.Fatalf("%s %s returned %d, expected %d with %q", method, tc.url, w.Code, tc.code, tc.contains)
		}
		if strings.Contains(w.Body.String(), "return amount") {
			t.Fatal("raw file contents exposed")
		}
	}
}
