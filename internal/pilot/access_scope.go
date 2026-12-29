package pilot

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"forgepilot/internal/forge"
)

const maxGrantedRepos = 256

func (a AccessEntry) clone() AccessEntry {
	a.Repositories = slices.Clone(a.Repositories)
	return a
}

func (a AccessEntry) Restricted() bool { return a.Scope != "all" }

func (a AccessEntry) AllowsRepo(name string) bool {
	if !a.Restricted() {
		return true
	}
	_, ok := slices.BinarySearch(a.Repositories, name)
	return a.Scope == "selected" && ok
}

func (a AccessEntry) validScope() bool {
	if a.Scope == "all" {
		return a.Repositories == nil
	}
	if a.Scope != "selected" || len(a.Repositories) == 0 || len(a.Repositories) > maxGrantedRepos {
		return false
	}
	for i, name := range a.Repositories {
		if !forge.ValidTarget(name, "main") || i > 0 && a.Repositories[i-1] >= name {
			return false
		}
	}
	return true
}

// nil is the legacy all-repository contract. Sending an empty array must
// never accidentally mint a global credential.
func (e *Engine) repositoryGrant(names []string) (AccessEntry, error) {
	if names == nil {
		return AccessEntry{Scope: "all"}, nil
	}
	a := AccessEntry{Scope: "selected", Repositories: slices.Clone(names)}
	slices.Sort(a.Repositories)
	if !a.validScope() {
		return AccessEntry{}, errors.New("请选择 1–256 个不同的授权仓库")
	}
	for _, name := range a.Repositories {
		if _, ok := e.cfg.repo(name); !ok || e.disabled(name) {
			return AccessEntry{}, errors.New("所选仓库未部署或已停用")
		}
	}
	return a, nil
}

func (e *Engine) GrantableRepositories() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	repos := []string{}
	for _, r := range e.cfg.Repos {
		if !e.disabled(r.Name) {
			repos = append(repos, r.Name)
		}
	}
	return repos
}

// Task IDs and repositories are immutable. Check the whole batch before
// dispatching any write. Do not reveal which ID was missing or out of scope.
func (e *Engine) AllowsTasks(a AccessEntry, ids ...string) bool {
	if !a.Restricted() {
		return true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(ids) == 0 || len(ids) > 200 {
		return false
	}
	wanted := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		wanted[id] = struct{}{}
	}
	for _, t := range e.db.Tasks {
		if _, ok := wanted[t.ID]; ok {
			if !a.AllowsRepo(t.Repo) {
				return false
			}
			delete(wanted, t.ID)
		}
	}
	return len(wanted) == 0
}

// Different identities must not share validators for differently filtered
// bytes, even if two browser sessions observe the same engine revision.
func (a AccessEntry) ViewTag(tag string) string {
	if !a.Restricted() || tag == "" {
		return tag
	}
	return fmt.Sprintf(`"%x"`, sha256.Sum256([]byte(a.ID+"/"+tag)))
}
