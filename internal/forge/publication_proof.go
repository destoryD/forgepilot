package forge

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
)

// PublicationProof belongs to exactly one private, approved journal. The
// digest binds the payload, including its prepared timestamp and original
// bytes. Marker is independent of commit metadata and is first disclosed
// only when creating or editing the PR body. It is public after that write.
type PublicationProof struct {
	Stage      string `json:"stage"`
	Digest     string `json:"publication_digest"`
	RepoID     int64  `json:"repo_id"`
	HeadSHA    string `json:"head_sha"`
	TreeSHA    string `json:"tree_sha"`
	AuthorID   int64  `json:"author_id"`
	AuthorType string `json:"author_type"`
	PRID       int64  `json:"pr_id,omitempty"`
	Marker     string `json:"marker,omitempty"`
}

var proofHex = regexp.MustCompile(`^[0-9a-f]{64}$`)

func publicationDigest(p Publication) string {
	b, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (q PublicationProof) validShape() bool {
	if !proofHex.MatchString(q.Digest) || q.RepoID <= 0 || q.AuthorID <= 0 || (q.AuthorType != "User" && q.AuthorType != "Bot") ||
		!objectID.MatchString(q.HeadSHA) || !objectID.MatchString(q.TreeSHA) || q.HeadSHA == q.TreeSHA || q.PRID < 0 {
		return false
	}
	switch q.Stage {
	case "ref":
		return q.Marker == ""
	case "create":
		return q.PRID == 0 && proofHex.MatchString(q.Marker)
	case "patch":
		return q.PRID > 0 && proofHex.MatchString(q.Marker)
	}
	return false
}

// Validate rejects a zero proof: absence has meaning only on initial entry,
// never as a durable checkpoint or a substitute for a missing journal.
func (q PublicationProof) Validate(p Publication) error {
	if !q.validShape() || validatePublication(p) != nil || p.PreparedAt.IsZero() || p.Body == "" ||
		(q.PRID > 0) != (p.ExpectedPR > 0) || (p.ExpectedPR > 0) != (p.ExpectedHead != "") ||
		p.ExpectedRepoID != 0 && (q.RepoID != p.ExpectedRepoID || q.PRID != p.ExpectedPRID) ||
		q.HeadSHA == p.ExpectedHead || q.HeadSHA == p.BaseSHA || q.Digest != publicationDigest(p) {
		return conflict("invalid publication checkpoint")
	}
	return nil
}

// CanAdvance checks the only two monotonic steps. The caller must separately
// validate next against the journal while holding the persistence lock.
func (q PublicationProof) CanAdvance(next PublicationProof) bool {
	if !next.validShape() {
		return false
	}
	if q == (PublicationProof{}) {
		return next.Stage == "ref"
	}
	if !q.validShape() || q.Stage != "ref" || next.Stage == "ref" {
		return false
	}
	q.Stage, q.Marker = next.Stage, next.Marker
	return q == next
}
