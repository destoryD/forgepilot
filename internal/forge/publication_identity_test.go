package forge

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// Use IDs above the range of exact integer round-trips through float64.
const (
	identityRepo int64 = 9007199254740993
	identityPull int64 = 9007199254740995
)

func TestIdentityLegacyJournalDigest(t *testing.T) {
	// Exact v1.17 correction fixture including the original field ordering.
	const legacy = `{"Repo":"a/b","Base":"main","BaseSHA":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","Branch":"forgepilot/test","Title":"Title","Body":"Second","ExpectedHead":"0000000000000000000000000000000000000001","ExpectedPR":7,"PreparedAt":"2026-10-05T12:00:00+01:00","Original":null,"Changes":{"new.go":"second"}}`
	const checksum = "9eb0cb083df8f7690ecd5b711e4abcf930b1bf2170bc0ffb0f1810b1310275e6"
	var p Publication
	if err := json.Unmarshal([]byte(legacy), &p); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(p)
	if err != nil || string(raw) != legacy || publicationDigest(p) != checksum {
		t.Fatal("old journal serialization changed", string(raw), err)
	}
	proof := PublicationProof{Stage: "ref", Digest: checksum, RepoID: identityRepo, PRID: identityPull,
		HeadSHA: strings.Repeat("2", 40), TreeSHA: strings.Repeat("d", 40), AuthorID: 23, AuthorType: "User"}
	if err := proof.Validate(p); err != nil {
		t.Fatal("existing proof invalidated", err)
	}
	p.ExpectedRepoID, p.ExpectedPRID = identityRepo, identityPull
	raw, err = json.Marshal(p)
	want := strings.TrimSuffix(legacy, "}") + `,"ExpectedRepoID":9007199254740993,"ExpectedPRID":9007199254740995}`
	if err != nil || string(raw) != want || publicationDigest(p) == checksum || proof.Validate(p) == nil {
		t.Fatal("new identities missing from digest", string(raw), err)
	}
	proof.Digest = publicationDigest(p)
	if err := proof.Validate(p); err != nil {
		t.Fatal("rebound proof", err)
	}
}

func TestIdentityStatusAllOutcomes(t *testing.T) {
	for _, want := range []string{"open", "conflict", "failed", "changes_requested", "closed", "merged"} {
		t.Run(want, func(t *testing.T) {
			s := statusServer()
			switch want {
			case "conflict":
				s.pr["mergeable"] = false
			case "changes_requested":
				s.reviews = []signalRow{s.review}
			case "failed":
				s.run["conclusion"] = "failure"
			case "closed", "merged":
				s.close(want == "merged")
			}
			c := s.client(t)
			// A later repository with the same name, PR number, refs and
			// head commit must be distinguishable to the scheduler.
			for i := range int64(2) {
				repo, id := identityRepo+i, identityPull+i
				s.pr["id"] = id
				s.pr["head"].(signalRow)["repo"].(signalRow)["id"] = repo
				s.pr["base"].(signalRow)["repo"].(signalRow)["id"] = repo
				s.combined["repository"].(signalRow)["id"] = repo
				got, err := c.Status(t.Context(), "a/b", 8)
				if err != nil || got.State != want || got.RepoID != repo || got.PRID != id {
					t.Fatalf("status %+v %v", got, err)
				}
			}
		})
	}
}

func TestIdentityPublishAndCorrect(t *testing.T) {
	s := trackedServer(t, false)
	s.repoID, s.pullID = identityRepo, identityPull
	first, err := s.replay(t)
	if err != nil || first.Number != 7 || first.RepoID != identityRepo || first.PRID != identityPull || s.proof.PRID != 0 {
		t.Fatalf("new publication %+v %v", first, err)
	}
	s.p.ExpectedPR, s.p.ExpectedHead = first.Number, first.HeadSHA
	s.p.ExpectedRepoID, s.p.ExpectedPRID = first.RepoID, first.PRID
	s.p.Body, s.p.Changes["new.go"] = "Second", "second"
	s.proof = PublicationProof{}
	second, err := s.replay(t)
	if err != nil || second.Number != first.Number || second.HeadSHA == first.HeadSHA || second.RepoID != first.RepoID || second.PRID != first.PRID ||
		s.proof.RepoID != identityRepo || s.proof.PRID != identityPull || s.patchRef != 1 || s.patchPR != 1 {
		t.Fatalf("correction %+v %v", second, err)
	}
}

func TestIdentityRecovery(t *testing.T) {
	for _, lost := range []string{"POST pulls", "PATCH git/refs/heads/forgepilot/test", "PATCH pulls/7"} {
		for _, terminal := range []string{"", "closed", "merged"} {
			t.Run(lost+"/"+terminal, func(t *testing.T) {
				s := trackedServer(t, strings.HasPrefix(lost, "PATCH"))
				s.repoID, s.pullID = identityRepo, identityPull
				if s.p.ExpectedPR != 0 {
					s.p.ExpectedRepoID, s.p.ExpectedPRID = s.repoID, s.pullID
				}
				s.lose = lost
				if _, err := s.replay(t); err == nil {
					t.Fatal("expected interruption")
				}
				if terminal != "" {
					s.state, s.merged = "closed", terminal == "merged"
					s.prSHA, s.branch = s.branch, ""
				}
				for range 2 {
					got, err := s.replay(t)
					if err != nil || got.RepoID != identityRepo || got.PRID != identityPull || got.Number != 7 || got.Terminal != terminal {
						t.Fatalf("recovery %+v %v", got, err)
					}
				}
				if s.createPR != 1 || s.createRef != 1 || s.patchRef > 1 || s.patchPR > 1 {
					t.Fatal("duplicated mutation on recovery")
				}
			})
		}
	}
}

func TestIdentityRejectsInvalidPairsBeforeIO(t *testing.T) {
	for _, pair := range [][2]int64{{0, 1}, {1, 0}, {1, -1}, {-1, 1}, {-1, -1}, {-1, 0}, {0, -1}, {1, 1}} {
		for _, repair := range []bool{false, true} {
			if repair && pair[0] > 0 && pair[1] > 0 {
				continue
			}
			s := trackedServer(t, repair)
			s.p.ExpectedRepoID, s.p.ExpectedPRID = pair[0], pair[1]
			raw, err := json.Marshal(s.p)
			var decoded Publication
			if err != nil || json.Unmarshal(raw, &decoded) == nil {
				t.Fatal("invalid pair survived journal deserialization", string(raw))
			}
			// The storage boundary rejects this pair before replay. Exercise the
			// adapter independently with the malformed in-memory value as well.
			if got, err := s.client(t).PublishTracked(t.Context(), s.p, s.proof, s.save); !errors.Is(err, ErrPublicationConflict) || got != (Pull{}) || len(s.ops) != 0 || s.proof != (PublicationProof{}) {
				t.Fatalf("pair=%v repair=%t result=%+v err=%v operations=%v", pair, repair, got, err, s.ops)
			}
		}
	}
}

func TestIdentityRejectsReplacementsBeforeAnyMutation(t *testing.T) {
	for _, mode := range []string{"replaced-repository", "replaced-pull", "wrong-list", "wrong-detail", "fork", "negative-id", "missing-id"} {
		t.Run(mode, func(t *testing.T) {
			s := trackedServer(t, true)
			s.p.ExpectedRepoID, s.p.ExpectedPRID = s.repoID, s.pullID
			switch mode {
			case "replaced-repository":
				s.repoID++
			case "replaced-pull":
				s.pullID++
			default:
				s.adjust = func(op string, row map[string]any) {
					switch {
					case mode == "wrong-list" && op == "GET pulls", mode == "wrong-detail" && op == "GET pulls/7":
						row["id"] = s.pullID + 1
					case mode == "fork" && op == "GET pulls/7":
						row["head"].(signalRow)["repo"].(signalRow)["id"] = s.repoID + 1
					case mode == "negative-id" && op == "GET pulls":
						row["id"] = -1
					case mode == "missing-id" && op == "GET pulls":
						delete(row, "id")
					}
				}
			}
			got, err := s.replay(t)
			if !errors.Is(err, ErrPublicationConflict) || got != (Pull{}) || s.proof != (PublicationProof{}) {
				t.Fatal(got, err)
			}
			for _, op := range s.ops {
				if !strings.HasPrefix(op, "GET ") {
					t.Fatalf("mutation before verification: %s", op)
				}
			}
		})
	}
}

func TestIdentityProofAndReplay(t *testing.T) {
	for _, lost := range []string{"PATCH git/refs/heads/forgepilot/test", "PATCH pulls/7"} {
		for _, field := range []string{"repo", "pr"} {
			t.Run(lost+"/"+field, func(t *testing.T) {
				s := trackedServer(t, true)
				s.p.ExpectedRepoID, s.p.ExpectedPRID = s.repoID, s.pullID
				s.lose = lost
				if _, err := s.replay(t); err == nil {
					t.Fatal("expected interruption")
				}
				original := s.proof
				if field == "repo" {
					s.proof.RepoID++
				} else {
					s.proof.PRID++
				}
				// The digest of the payload is unchanged. An otherwise well-
				// formed checkpoint cannot change the binding independently.
				if !s.proof.validShape() || s.proof.Digest != publicationDigest(s.p) || s.proof.Validate(s.p) == nil {
					t.Fatal("accepted mismatched checkpoint")
				}
				mark := len(s.ops)
				if got, err := s.replay(t); !errors.Is(err, ErrPublicationConflict) || got != (Pull{}) || len(s.ops) != mark {
					t.Fatalf("invalid proof caused I/O: %+v %v", got, err)
				}
				s.proof = original
				if field == "repo" {
					s.repoID++
				} else {
					s.pullID++
				}
				s.state, s.merged = "closed", true
				if got, err := s.replay(t); !errors.Is(err, ErrPublicationConflict) || got != (Pull{}) {
					t.Fatal("adopted replacement", got, err)
				}
				for _, op := range s.ops[mark:] {
					if !strings.HasPrefix(op, "GET ") {
						t.Fatal("mutated replacement", op)
					}
				}
			})
		}
	}
}

func TestIdentityRecheckedAcrossCheckpoint(t *testing.T) {
	for _, stage := range []string{"ref", "patch"} {
		for _, field := range []string{"repo", "pr"} {
			t.Run(stage+"/"+field, func(t *testing.T) {
				s := trackedServer(t, true)
				s.p.ExpectedRepoID, s.p.ExpectedPRID = s.repoID, s.pullID
				got, err := s.client(t).PublishTracked(t.Context(), s.p, s.proof, func(q PublicationProof) error {
					if err := s.save(q); err != nil {
						return err
					}
					if q.Stage == stage {
						if field == "repo" {
							s.repoID++
						} else {
							s.pullID++
						}
					}
					return nil
				})
				if !errors.Is(err, ErrPublicationConflict) || got != (Pull{}) || s.proof.Stage != stage || s.patchPR != 0 || stage == "ref" && s.patchRef != 0 {
					t.Fatal("mutation applied to changed target", got, err)
				}
			})
		}
	}
}
