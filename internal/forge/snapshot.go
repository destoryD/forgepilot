package forge

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	maxText    = 20 << 20
	maxFile    = 1 << 20
	maxEntries = 40000
)

type Snapshot struct {
	SHA   string
	Files map[string]string
}

var (
	deviceName  = regexp.MustCompile(`(?i)^(con|conin\$|conout\$|prn|aux|nul|com[0-9¹²³]|lpt[0-9¹²³]) *(\..*)?$`)
	secretName  = regexp.MustCompile(`(?i)^(\.env($|[.-])|\.netrc$|\.npmrc$|\.pypirc$|\.aws$|\.ssh$|\.kube$|\.docker$|\.gnupg$|\.git-credentials$|\.gitmodules$|id_(rsa|ed25519|dsa|ecdsa)|credentials?($|[.-])|secrets?($|[.-])|.*\.(pem|p8|key|p12|pfx|jks|keystore|kdbx|tfstate|crt|cer|der)$)`)
	secretValue = regexp.MustCompile(`(?s:-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|\z))|(?:gh[opsur]_|github_pat_)[A-Za-z0-9_]{28,}|(?:AKIA|ASIA)[A-Z0-9]{16}|sk-[A-Za-z0-9_-]{30,}|AIza[A-Za-z0-9_-]{35}|xox[baprs]-[A-Za-z0-9-]{20,}`)
)

func safePath(name string) bool {
	if len(name) > 1024 || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:*?\"<>|") || secretValue.MatchString(name) {
		return false
	}
	for _, r := range name {
		if r < 32 || r == 127 {
			return false
		}
	}
	for _, d := range strings.Split(name, "/") {
		switch strings.ToLower(d) {
		case ".git", ".github", ".hg", ".svn", "node_modules", ".venv", "__pycache__":
			return false
		}
		if len(d) > 255 || strings.HasSuffix(d, ".") || strings.HasSuffix(d, " ") || deviceName.MatchString(d) || secretName.MatchString(d) {
			return false
		}
	}
	return true
}

func safeText(data []byte) bool {
	return len(data) <= maxFile && utf8.Valid(data) && !bytes.ContainsRune(data, 0) && !secretValue.Match(data)
}

// Snapshot reads one immutable zipball, not a moving branch or a succession of
// per-file requests. Unzip into a bounded map, never onto the host filesystem.
func (c *Client) Snapshot(ctx context.Context, repo, ref string) (Snapshot, error) {
	sha, err := c.resolve(ctx, repo, ref)
	if err != nil {
		return Snapshot{}, err
	}
	var b []byte
	if err = c.api(ctx, "GET", "/repos/"+repo+"/zipball/"+sha, nil, &b); err != nil {
		return Snapshot{}, err
	}
	files, err := readArchive(ctx, b)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{SHA: sha, Files: files}, nil
}

func readArchive(ctx context.Context, b []byte) (map[string]string, error) {
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, err
	}
	if len(z.File) > maxEntries {
		return nil, errors.New("too many files in repository archive")
	}
	out := map[string]string{}
	// Directory entries may be omitted from a zipball. Track implicit parents
	// to reject file/directory and directory spelling conflicts on every OS.
	seen := map[string]string{}
	total, processed := 0, 0
	var prefix string
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !f.Mode().IsRegular() || f.UncompressedSize64 > maxFile {
			continue
		}
		top, rel, ok := strings.Cut(f.Name, "/")
		if !ok || top == "" || top == "." || top == ".." || strings.Contains(top, "\\") || !safePath(rel) {
			continue
		}
		if prefix == "" {
			prefix = top
		}
		if top != prefix {
			return nil, errors.New("multiple repository archive roots")
		}
		processed += int(f.UncompressedSize64)
		if processed > 128<<20 {
			return nil, errors.New("repository archive exceeds expanded size limit")
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		file, err := io.ReadAll(io.LimitReader(r, maxFile+1))
		r.Close()
		if err != nil {
			return nil, err
		}
		if !safeText(file) {
			continue
		}
		total += len(file)
		if total > maxText {
			return nil, errors.New("repository exceeds 20 MiB text limit")
		}
		for i := strings.LastIndexByte(rel, '/'); i > 0; i = strings.LastIndexByte(rel[:i], '/') {
			parent := rel[:i]
			key := strings.ToLower(parent)
			if prev, ok := seen[key]; ok {
				if _, file := out[prev]; file || prev != parent {
					return nil, errors.New("conflicting directory in repository")
				}
				break // its ancestors were already checked
			}
			seen[key] = parent
			if len(seen) > 2*maxEntries {
				return nil, errors.New("too many implicit directories in repository")
			}
		}
		key := strings.ToLower(rel)
		if _, exists := seen[key]; exists {
			return nil, errors.New("duplicate case-insensitive path in repository")
		}
		seen[key] = rel
		out[rel] = string(file)
	}
	if len(out) == 0 {
		return nil, errors.New("empty repository snapshot")
	}
	return out, nil
}
