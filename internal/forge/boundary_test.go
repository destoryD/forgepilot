package forge

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func archiveWith(t testing.TB, paths ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, filename := range paths {
		w, err := z.Create("project/" + filename)
		if err != nil {
			t.Fatal(err)
		}
		if filename != "empty" {
			if _, err := fmt.Fprint(w, "content"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestArchiveAmbiguities(t *testing.T) {
	for _, paths := range [][]string{
		{"empty", "empty/a"}, {"a", "a/b"}, {"a/b", "a"}, {"Dir/a", "dir/b"}, {"dir/a", "dir/A"}, {"a/b", "a/b"}, {"Dir/a/b", "dir/C/d"},
	} {
		if _, err := readArchive(t.Context(), archiveWith(t, paths...)); err == nil {
			t.Errorf("accepted ambiguous paths %v", paths)
		}
	}
	files, err := readArchive(t.Context(), archiveWith(t, "a/b/c", "a/b/d", "a/e", "empty"))
	if err != nil || len(files) != 4 {
		t.Fatalf("valid directories rejected: %v %v", files, err)
	}
	for _, unsafe := range []string{"CONIN$", "nested/CONOUT$.txt", "COM¹", "Lpt².tmp", "nul .txt", strings.Repeat("a", 256), "doc/ghp_" + strings.Repeat("z", 36)} {
		if safePath(unsafe) {
			t.Errorf("accepted unsafe name %q", unsafe)
		}
	}
}

func TestRemoteCredentialFiltering(t *testing.T) {
	key := "-----BEGIN " + "OPENSSH PRIVATE KEY-----\nprivate body\n-----END OPENSSH PRIVATE KEY-----"
	for _, s := range []string{key, strings.Split(key, "-----END")[0], "AIza" + strings.Repeat("z", 35), "xoxb-" + strings.Repeat("b", 22), "sk-" + strings.Repeat("z", 30), "github_pat_" + strings.Repeat("y", 42)} {
		if safeText([]byte(s)) || excerpt(s, 600) != "[redacted]" {
			t.Fatal("secret not removed")
		}
	}
	c := fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewEncoder(w).Encode([]map[string]any{{"title": "Look\r\n" + "ghp_" + strings.Repeat("z", 36), "body": key + " description", "number": 1, "state": "open", "labels": []any{map[string]string{"name": "bot"}}}}); err != nil {
			t.Fatal(err)
		}
	})
	issues, err := c.Issues(t.Context(), "a/b", "bot")
	if err != nil || len(issues) != 1 || issues[0].Title != "Look [redacted]" || issues[0].Body != "[redacted] description" {
		t.Fatal(issues, err)
	}
}

func TestInstallationTokenRejected(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	for _, mode := range []string{"read", "write", "always", "rotated", "pat"} {
		t.Run(mode, func(t *testing.T) {
			c := &Client{AppID: "1", InstallationID: "2", PrivateKey: pemKey, cached: "revoked", expires: time.Now().Add(time.Hour)}
			if mode == "pat" {
				c.Token = "revoked"
			}
			var calls, mints int
			c.transport = localTransport(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/app/installations/2/access_tokens":
					mints++
					fmt.Fprintf(w, `{"token":"fresh","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
				case "/test":
					calls++
					if r.Header.Get("Authorization") == "Bearer fresh" && mode != "always" {
						fmt.Fprint(w, "{}")
						return
					}
					if mode == "rotated" {
						c.mu.Lock()
						c.cached = "fresh"
						c.mu.Unlock()
					}
					w.WriteHeader(401)
				default:
					t.Fatal("unexpected path", r.URL.Path)
				}
			})
			method := "GET"
			if mode == "write" {
				method = "POST"
			}
			err := c.api(t.Context(), method, "/test", nil, nil)
			switch mode {
			case "read", "rotated":
				wantMints := 1
				if mode == "rotated" {
					wantMints = 0
				}
				if err != nil || calls != 2 || mints != wantMints || c.cached != "fresh" {
					t.Fatal(calls, mints, err)
				}
			case "always":
				if !errors.Is(err, unauthorized) || calls != 2 || mints != 1 || c.cached != "" {
					t.Fatal(calls, mints, err)
				}
			default:
				if !errors.Is(err, unauthorized) || calls != 1 || mints != 0 || mode == "write" && c.cached != "" {
					t.Fatal(calls, mints, err)
				}
			}
		})
	}
}

func TestPagedFailures(t *testing.T) {
	for _, overflow := range []bool{false, true} {
		var pages int
		c := fakeGitHub(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/a/b/commits/" + baseSHA + "/check-runs":
				pages++
				if r.URL.Query().Get("page") != fmt.Sprint(pages) || r.URL.Query().Get("filter") != "latest" {
					t.Fatal(r.URL)
				}
				if overflow || pages == 1 {
					total := 101
					if overflow {
						total = 501
					}
					fmt.Fprintf(w, `{"total_count":%d,"check_runs":[`, total)
					for i := 0; i < 100; i++ {
						if i > 0 {
							fmt.Fprint(w, ",")
						}
						id := (pages-1)*100 + i + 1
						fmt.Fprintf(w, `{"id":%d,"head_sha":%q,"name":"check-%d","status":"completed","conclusion":"success"}`, id, baseSHA, id)
					}
					fmt.Fprint(w, "]}")
				} else {
					fmt.Fprintf(w, `{"total_count":101,"check_runs":[{"id":101,"head_sha":%q,"status":"completed","name":"late failure","conclusion":"timed_out"}]}`, baseSHA)
				}
			case "/repos/a/b/commits/" + baseSHA + "/status":
				fmt.Fprintf(w, `{"sha":%q,"repository":{"full_name":"a/b"},"state":"success","statuses":[{"context":"ci","state":"success"}]}`, baseSHA)
			default:
				t.Fatal(r.URL)
			}
		})
		result, err := c.failures(t.Context(), "a/b", baseSHA, 0)
		info := result.text
		if overflow {
			if pages != 5 || err == nil {
				t.Fatal(pages, err)
			}
		} else if pages != 2 || err != nil || !strings.Contains(info, "late failure") {
			t.Fatal(pages, info, err)
		}
	}
}

func BenchmarkReadArchive(b *testing.B) {
	names := make([]string, 1000)
	for i := range names {
		names[i] = fmt.Sprintf("pkg/%d/src/%d.go", i/100, i)
	}
	data := archiveWith(b, names...)
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		if _, err := readArchive(b.Context(), data); err != nil {
			b.Fatal(err)
		}
	}
}
