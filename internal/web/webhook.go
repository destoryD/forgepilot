package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"forgepilot/internal/pilot"
)

const maxWebhookBody = 1 << 20

// An empty deployment secret disables the endpoint. The secret is local to
// this handler, not part of API settings, the task state, or any event log.
func ValidateWebhookSecret(secret string) error {
	if secret == "" {
		return nil
	}
	if len(secret) < 32 || len(secret) > 256 || !utf8.ValidString(secret) || strings.IndexFunc(secret, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) >= 0 {
		return errors.New("FORGEPILOT_WEBHOOK_SECRET must be 32–256 UTF-8 bytes without whitespace or control characters")
	}
	return nil
}

func githubWebhookRoutes(mux *http.ServeMux, e *pilot.Engine, secrets ...string) {
	const path = "POST /hooks/github"
	if len(secrets) != 1 || secrets[0] == "" || ValidateWebhookSecret(secrets[0]) != nil || !e.WebhooksEnabled() {
		mux.HandleFunc(path, http.NotFound)
		return
	}
	secret := []byte(secrets[0])
	limits := newRequestLimits()
	slots := make(chan struct{}, 4)
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		if !limits.allow(w, limits.failed, peerIP(r), 120, true) || !limits.allow(w, limits.writes, "all", 240, true) {
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.Header().Set("Retry-After", "2")
			reply(w, 429, "error", "Webhook 接收繁忙")
			return
		}
		typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || typ != "application/json" || len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Encoding") != "" {
			reply(w, 415, "error", "请发送未压缩的 JSON")
			return
		}
		if r.ContentLength > maxWebhookBody {
			reply(w, 413, "error", "Webhook 超过 1 MiB")
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			reply(w, 413, "error", "Webhook 超过 1 MiB")
			return
		}
		if err != nil {
			reply(w, 400, "error", "Webhook 读取失败")
			return
		}
		signatures := r.Header.Values("X-Hub-Signature-256")
		if len(signatures) != 1 || !validGitHubSignature(raw, secret, signatures[0]) {
			reply(w, 401, "error", "Webhook 签名无效")
			return
		}
		events, ids := r.Header.Values("X-GitHub-Event"), r.Header.Values("X-GitHub-Delivery")
		if len(events) != 1 || len(ids) != 1 || events[0] == "" || len(events[0]) > 64 || strings.Contains(events[0], ",") || !validObject(raw) {
			reply(w, 400, "error", "Webhook 格式有误")
			return
		}
		signal, err := parseGitHubSignal(events[0], raw)
		if err != nil {
			reply(w, 400, "error", "Webhook 格式有误")
			return
		}
		sum := sha256.Sum256(raw)
		signal.ID, signal.Digest = strings.ToLower(ids[0]), hex.EncodeToString(sum[:])
		switch e.AcceptWebhook(signal) {
		case nil:
			reply(w, 202, "status", "accepted")
		case pilot.ErrWebhookInvalid:
			reply(w, 400, "error", "Webhook 投递编号无效")
		case pilot.ErrRestoreRequired:
			reply(w, 503, "error", "Webhook 接收暂时停用")
		case pilot.ErrWebhookBusy:
			w.Header().Set("Retry-After", "30")
			reply(w, 429, "error", "Webhook 队列已满")
		default:
			reply(w, 503, "error", "Webhook 存储暂不可用")
		}
	})
}

func validGitHubSignature(raw, secret []byte, signature string) bool {
	s, ok := strings.CutPrefix(signature, "sha256=")
	if !ok || len(s) != sha256.Size*2 {
		return false
	}
	actual, err := hex.DecodeString(s)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(raw)
	return hmac.Equal(actual, mac.Sum(nil))
}

type hookCheck struct {
	SHA        string `json:"head_sha"`
	Branch     string `json:"head_branch"`
	Conclusion string `json:"conclusion"`
}

// Only extract routing hints. Ignore all descriptions, patches, URLs,
// labels, review verdicts and merge claims in the body.
func parseGitHubSignal(event string, raw []byte) (pilot.WebhookSignal, error) {
	var p struct {
		Action string `json:"action"`
		Repo   struct {
			Name string `json:"full_name"`
		} `json:"repository"`
		Issue struct {
			Number int `json:"number"`
		} `json:"issue"`
		Pull struct {
			Number int `json:"number"`
		} `json:"pull_request"`
		Workflow hookCheck `json:"workflow_run"`
		Suite    hookCheck `json:"check_suite"`
		Run      struct {
			hookCheck
			Suite hookCheck `json:"check_suite"`
		} `json:"check_run"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return pilot.WebhookSignal{}, err
	}
	s := pilot.WebhookSignal{Repo: p.Repo.Name}
	switch event {
	case "issues":
		if p.Issue.Number > 0 && slices.Contains([]string{"opened", "reopened", "labeled", "edited"}, p.Action) {
			s.Kind = "issue"
		}
	case "pull_request", "pull_request_review":
		if event == "pull_request" && slices.Contains([]string{"opened", "reopened", "synchronize", "closed", "ready_for_review"}, p.Action) ||
			event == "pull_request_review" && (p.Action == "submitted" || p.Action == "dismissed") {
			s.Kind, s.Number = "pr", p.Pull.Number
		}
	case "workflow_run", "check_suite", "check_run":
		check := p.Workflow
		if event == "check_suite" {
			check = p.Suite
		}
		if event == "check_run" {
			check = p.Run.hookCheck
			check.Branch = p.Run.Suite.Branch
		}
		if p.Action == "completed" && check.SHA != "" {
			s.Kind, s.HeadSHA, s.HeadBranch = "ci", check.SHA, check.Branch
			s.Failed = slices.Contains([]string{"failure", "timed_out", "startup_failure"}, check.Conclusion)
		}
	}
	return s, nil
}
