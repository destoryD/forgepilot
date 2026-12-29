package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"forgepilot/internal/agent"
)

func TestConfigCredentialGuardRejectsExportedValuesBeforeValidation(t *testing.T) {
	e, _ := liveHarness(t)
	e.models = &agent.Client{APIKey: "eight888"}
	e.SetProviderKeys(map[string]string{"extra": "opaque-primary", "short": "model"})
	e.SetProviderPools(map[string]*agent.KeyPool{
		"default": mustModelPool(t, "eight888", "rotating-key"),
		"extra":   mustModelPool(t, "opaque-primary", "opaque-backup"),
	})
	valid := e.cfg
	valid.Endpoint = "https://compat.invalid/proxy/openai/v1"
	valid.Providers = []Provider{{ID: "extra", Endpoint: "https://compatible.invalid/custom/v1"}}
	valid.ModelKeyEnvs = map[string][]string{"default": {"FORGEPILOT_MODEL_KEY_2"}, "extra": {"FORGEPILOT_PROVIDER_EXTRA_KEY_2"}}
	valid.Model = "my-model-v1"
	if err := e.ValidateConfig(valid); err != nil {
		t.Fatal(err)
	}
	for i, patch := range []func(*Config){
		func(c *Config) { c.Model = "pre-eight888-end" },
		func(c *Config) { c.Reviewer = "model" }, // short key, exact match
		func(c *Config) { c.Endpoint = "https://compat.invalid/private/opaque-primary/v1" },
		func(c *Config) {
			c.Providers = []Provider{{ID: "opaque-backup", Endpoint: "https://secondary.invalid"}}
		},
		func(c *Config) { c.Scanners = []string{"invalid-rotating-key"} },
		func(c *Config) {
			c.Team = &AgentTeam{Specialists: []Specialist{{Name: "opaque-primary", Stage: "invalid"}}}
		},
		func(c *Config) { c.ModelKeyEnvs = map[string][]string{"opaque-backup": {"x"}} },
		func(c *Config) { c.Repos = []Repo{{Name: "repo/opaque-primary"}} },
		func(c *Config) { c.Repos = []Repo{{Command: []string{"test", "rotating-key"}}} },
		func(c *Config) {
			c.Team = &AgentTeam{Reviewer: agent.Profile{Fallback: &agent.Fallback{Model: "opaque-backup"}}}
		},
		func(c *Config) {
			s := "opaque-primary"
			c.ModelRoutes = []ModelRoute{{Reviewer: &ModelTarget{Provider: &s}}}
		},
		func(c *Config) { c.Workflow = &Workflow{BodySuffix: "pre-opaque-backup-end"} },
		func(c *Config) { c.PromptTemplates = []PromptTemplate{{ID: "opaque-primary", Body: "safety"}} },
	} {
		cfg := valid
		patch(&cfg)
		if err := e.ValidateConfig(cfg); err != ErrConfigCredential {
			t.Fatalf("case %d returned a non-generic error or accepted a key", i)
		}
	}
}

func TestConfigCredentialGuardRejectsDraftPreviewAndSave(t *testing.T) {
	e, _ := liveHarness(t)
	e.models = &agent.Client{APIKey: "opaque-default"}
	e.SetProviderKeys(map[string]string{"extra": "opaque-extra"})
	e.SetProviderPools(map[string]*agent.KeyPool{"extra": mustModelPool(t, "opaque-extra", "opaque-rotated")})
	before := digest(e.db)
	revision := e.revision()
	for i, draft := range []string{
		`{"model":"opaque-\u0064efault"}`,
		`{"agents":{"planner":{"enabled":false,"prompt":"unrelated opaque-extra text"}}}`,
		`{"agents":{"specialists":[{"name":"opaque-default","stage":"bad"}]}}`,
		`{"agents":{"reviewer":{"fallback":{"model":"opaque-extra"}}}}`,
		`{"prompt_templates":[{"id":"one","name":"Name","body":"opaque-rotated"}]}`,
		`{"model_routes":[{"source":"issue","main":{"model":"prefix-opaque-rotated"}}]}`,
		`{"scanners":["unknown-opaque-default"]}`,
	} {
		patch := policyPatch(t, e, draft)
		prompt, err := e.PreviewPrompts(PromptPreviewRequest{Revision: revision, Values: patch.Values})
		if err != ErrConfigCredential || len(prompt.Roles) > 0 {
			t.Fatalf("prompt preview %d accepted a key", i)
		}
		flow, err := e.PreviewWorkflow(WorkflowPreviewRequest{Revision: revision, Repo: "demo/checkout", Source: "manual", Values: patch.Values})
		if err != ErrConfigCredential || flow.Revision != "" {
			t.Fatalf("workflow preview %d accepted a key", i)
		}
		if err := e.UpdateSettings(patch); err != ErrConfigCredential {
			t.Fatalf("save %d accepted a key", i)
		}
	}
	if digest(e.db) != before || e.revision() != revision {
		t.Fatal("a rejected draft changed persisted settings")
	}
	applyPolicy(t, e, `{"model":"gateway/compatible","agents":{"main":{"prompt":"Use configured FORGEPILOT_MODEL_KEY_2."}}}`)
}

func TestConfigCredentialGuardStartupAndHistoricalRotation(t *testing.T) {
	harness, store := liveHarness(t)
	cfg := harness.defaults
	cfg.Data = filepath.Join(t.TempDir(), "state")
	cfg.Providers = []Provider{{ID: "extra", Endpoint: "https://secondary.invalid/v1"}}
	open := func(c Config, key string) (*Engine, error) {
		return OpenWithProviderKeys(c, store, &agent.Client{APIKey: "opaque-default"}, harness.test,
			map[string]string{"extra": "opaque-extra"}, map[string]*agent.KeyPool{"extra": mustModelPool(t, "opaque-extra", key)})
	}
	bad := cfg
	bad.Scanners = []string{"invalid-opaque-backup"}
	if _, err := open(bad, "opaque-backup"); err != ErrConfigCredential {
		t.Fatal("deployment exposed an invalid field")
	}
	if _, err := os.Stat(cfg.Data); !os.IsNotExist(err) {
		t.Fatal("invalid deployment created a state directory")
	}
	e, err := open(cfg, "old-backup")
	if err != nil {
		t.Fatal(err)
	}
	applyPolicy(t, e, `{"model":"future-opaque-backup"}`)
	historicalID := e.revision()
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot := func() []byte {
		raw, err := os.ReadFile(e.path)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	before := snapshot()
	if _, err := open(cfg, "opaque-backup"); !errors.Is(err, ErrConfigCredential) || strings.Contains(err.Error(), "opaque-backup") {
		t.Fatal("newly conflicting active policy was not safely refused")
	}
	if !bytes.Equal(snapshot(), before) {
		t.Fatal("startup failure rewrote the volume")
	}
	e, err = open(cfg, "old-backup")
	if err != nil {
		t.Fatal(err)
	}
	applyPolicy(t, e, `{"model":"clean"}`)
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = open(cfg, "opaque-backup")
	if err != nil {
		t.Fatal("an inactive history entry should not block safe startup")
	}
	defer e.Close()
	before = snapshot()
	settings, _ := json.Marshal(e.Settings(true))
	if bytes.Contains(settings, []byte("opaque-backup")) {
		t.Fatal("history payload leaked through settings")
	}
	preview, err := e.PreviewVersion(historicalID)
	if err != ErrConfigCredential || len(preview.Changes) > 0 {
		t.Fatal("exposed a historical credential")
	}
	if err = e.UpdateSettings(SettingsPatch{Revision: e.revision(), Rollback: historicalID}); err != ErrConfigCredential {
		t.Fatal("rollback activated a credential")
	}
	if !bytes.Equal(snapshot(), before) || e.cfg.Model != "clean" {
		t.Fatal("failed rollback rewrote safe policy")
	}
}
