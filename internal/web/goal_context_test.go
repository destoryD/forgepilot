package web

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"forgepilot/internal/pilot"
)

// These reads must neither run the goal nor fetch the remote repository.
// webhookClients has no service implementation, so any such activity fails.
func TestGoalContextHTTP(t *testing.T) {
	cfg := pilot.Defaults()
	cfg.Mode, cfg.Data, cfg.Model, cfg.Endpoint = "live", t.TempDir(), "model", "https://model.invalid/v1"
	cfg.InputPrice, cfg.OutputPrice = 1, 1
	for _, name := range []string{"demo/checkout", "demo/other"} {
		cfg.Repos = append(cfg.Repos, pilot.Repo{Name: name, Base: "main", Paths: []string{"src/"}, Image: "test", Command: []string{"check"}})
	}
	open := func() *pilot.Engine {
		e, err := pilot.Open(cfg, webhookClients{}, webhookClients{}, func(context.Context, string, []string, map[string]string) (string, error) {
			t.Error("test outside worker")
			return "", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close() })
		return e
	}
	e := open()
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	h := Handler(e, fixtureRoot)
	mint := func(repo string) string {
		key, _, err := e.MintForRepos("viewer", "viewer", 1, []string{repo})
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	reader, other := mint("demo/checkout"), mint("demo/other")
	const plan = `{"repo":"demo/checkout","title":"重构","steps":[{"title":"接口"},{"title":"实施","depends_on":[1]}]}`
	accountHTTP(t, h, fixtureRoot, "v1/goals", plan, 200)
	steps := e.GoalBoard().Goals[0].Steps
	path := "v1/tasks/" + steps[1].ID
	if strings.Contains(accountHTTP(t, h, reader, path, "", 200), "goal_context") {
		t.Fatal("default enabled")
	}
	body := func(value string) string {
		return fmt.Sprintf(`{"revision":%q,"values":{"workflow":{"goal_context_files":%s}}}`, e.Settings(true).Revision, value)
	}
	accountHTTP(t, h, reader, "v1/settings", body("2"), 403)
	for _, wrong := range []string{"-1", "9", "null", "1.5", "false", `"3"`} {
		accountHTTP(t, h, fixtureRoot, "v1/settings", body(wrong), 409)
	}
	accountHTTP(t, h, fixtureRoot, "v1/settings", body("8"), 200)
	if strings.Contains(accountHTTP(t, h, other, path, "", 404), "goal_context") || strings.Contains(accountHTTP(t, h, reader, "tasks/"+steps[0].ID, "", 200), "goal_context") {
		t.Fatal("unauthorized or unrelated preview")
	}
	accountHTTP(t, h, reader, "tasks/"+steps[1].ID+"/retry", `{}`, 403)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open()
	h = Handler(e, fixtureRoot)
	var reply struct {
		Goal *pilot.GoalContextInfo `json:"goal_context"`
	}
	if err := json.Unmarshal([]byte(accountHTTP(t, h, reader, path, "", 200)), &reply); err != nil || reply.Goal == nil || reply.Goal.Limit != 8 || reply.Goal.Dependencies != 1 || reply.Goal.Completed != 0 || reply.Goal.Candidates != 0 || reply.Goal.Paths == nil {
		t.Fatal(err, reply.Goal)
	}
	accountHTTP(t, h, fixtureRoot, "v1/settings", body("0"), 200)
	if strings.Contains(accountHTTP(t, h, reader, path, "", 200), "goal_context") {
		t.Fatal("not disabled")
	}
}
