package pilot

import (
	"strings"
	"testing"
)

func TestRepoPolicyNewFileLineCounts(t *testing.T) {
	cfg := Defaults()
	r := Repo{Name: "demo/checkout", Paths: []string{"src/"}}
	cfg.RepoPolicies = RepoPolicies{{Repo: r.Name, Lines: 1}}
	for _, tc := range []struct {
		before, after string
		want          int
	}{
		{"", "single", 1}, {"", "single\n", 1}, {"", "single\n\n", 2}, {"", "one\ntwo\n", 2},
		{"before", "after", 2}, {"before\n", "before\nafter\n", 1}, {"before", "before\n", 1},
		{"before\n\n", "before\n", 1}, {"before\n", "after\n", 2},
	} {
		n, _ := changes(tc.before, tc.after)
		if n != tc.want {
			t.Fatalf("changes(%q,%q) = %d, expected %d", tc.before, tc.after, n, tc.want)
		}
		diff, err := checkPatch(cfg, r, map[string]string{"src/y": tc.before}, map[string]string{"src/y": tc.after})
		if (err == nil) != (tc.want == 1) {
			t.Fatal("wrong policy decision", tc, err)
		}
		if tc.before == "" && tc.want == 1 && diff != "--- a/src/y\n+++ b/src/y\n@@ -1,0 +1,1 @@\n+single\n" {
			t.Fatal("extra diff line", diff)
		}
	}
}

func TestRepoPolicyLegacyAdditionReview(t *testing.T) {
	e, _ := liveHarness(t)
	applyPolicy(t, e, `{"require_approval":true}`)
	if !e.step(t.Context()) {
		t.Fatal("no approval")
	}
	job := e.db.Tasks[0]
	pub := e.db.Pending[job.ID]
	pub.Changes["src/z"] = "first\nsecond\n"
	job.JournalDigest = digest(pub)
	const old = "--- a/src/y\n+++ b/src/y\n@@ -1,1 +1,1 @@\n-old\n+new\n--- a/src/z\n+++ b/src/z\n@@ -1,0 +1,3 @@\n+first\n+second\n+"
	job.Diff = old
	job.Files = []string{"src/y", "src/z"}
	if err := e.save(); err != nil {
		t.Fatal(err)
	}
	x, _ := bootCallSnapshot(t, e, callSnapshot(t, e))
	v := x.find(job.ID)
	for _, malformed := range []string{old + "\n", strings.TrimSuffix(old, "+"), strings.Replace(old, "+first", "+fake", 1)} {
		v.Diff = malformed
		if x.Decide(v.ID, v.ApprovalID, "approve", "") == nil {
			t.Fatal("accepted a modified legacy diff")
		}
	}
	v.Diff = old
	applyPolicy(t, x, `{"repo_policies":[{"repo":"demo/checkout","max_lines":3}]}`)
	if x.Decide(v.ID, v.ApprovalID, "approve", "") == nil {
		t.Fatal("legacy bypassed current limit")
	}
	applyPolicy(t, x, `{"repo_policies":[{"repo":"demo/checkout","max_lines":4}]}`)
	if err := x.Decide(v.ID, v.ApprovalID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	y, f := bootCallSnapshot(t, x, callSnapshot(t, x))
	if !y.step(t.Context()) || y.find(job.ID).Status != "pr_open" || len(f.publications) != 1 || len(f.requested) != 0 || f.publications[0].Changes["src/z"] != "first\nsecond\n" {
		t.Fatal("legacy journal did not replay once", y.find(job.ID).Error)
	}
}
