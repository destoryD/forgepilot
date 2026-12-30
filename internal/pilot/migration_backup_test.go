package pilot

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLegacyBackupPublication(t *testing.T) {
	raw := []byte("original bytes\n")
	for _, stage := range []string{"sync", "collision", "retry"} {
		t.Run(stage, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "live.json")
			backup := path + ".v9.bak"
			failure := errors.New("sync failed")
			var temporary string
			err := ensureLegacyBackup(backup, raw, func(f *os.File) error {
				temporary = f.Name()
				if _, err := os.Lstat(backup); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("published before file sync", err)
				}
				if b, err := os.ReadFile(temporary); err != nil || !bytes.Equal(b, raw) {
					t.Fatal("incomplete temporary file", err)
				}
				if stage == "sync" {
					return failure
				}
				if err := f.Sync(); err != nil {
					return err
				}
				if stage == "collision" {
					if err := os.WriteFile(backup, []byte("other"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				return nil
			})
			if _, statErr := os.Lstat(temporary); temporary == "" || !errors.Is(statErr, os.ErrNotExist) {
				t.Fatal("temporary file missing at sync or not cleaned up", statErr)
			}
			b, readErr := os.ReadFile(backup)
			switch stage {
			case "sync":
				if !errors.Is(err, failure) || !errors.Is(readErr, os.ErrNotExist) {
					t.Fatal("failed sync published a backup", err, readErr)
				}
			case "collision":
				if err == nil || readErr != nil || string(b) != "other" {
					t.Fatal("replaced a competing backup", err, readErr)
				}
			case "retry":
				if err != nil || readErr != nil || !bytes.Equal(b, raw) {
					t.Fatal("backup does not match", err, readErr)
				}
				before, err := os.Stat(backup)
				if err != nil || runtime.GOOS != "windows" && before.Mode().Perm() != 0600 {
					t.Fatal("expected private backup", err)
				}
				if runtime.GOOS != "windows" {
					err = ensureLegacyBackup(backup, raw, func(f *os.File) error {
						if f.Name() != backup {
							t.Fatal("retry must sync the original file")
						}
						return failure
					})
					if !errors.Is(err, failure) {
						t.Fatal("retry ignored file sync failure", err)
					}
				}
				if err := backupLegacy(path, 9, raw); err != nil {
					t.Fatal(err)
				}
				if after, err := os.Stat(backup); err != nil || !os.SameFile(before, after) {
					t.Fatal("retry replaced the original backup", err)
				}
			}
		})
	}
}

func TestLegacyBackupRejectsDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo.json")
	if err := os.Mkdir(path+".v1.bak", 0700); err != nil {
		t.Fatal(err)
	}
	if err := backupLegacy(path, 1, []byte("state")); err == nil {
		t.Fatal("accepted a directory")
	}
}

func TestLegacyBackupRejectsSymlink(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo.json")
	raw := []byte("same bytes")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	link := path + ".v2.bak"
	if err := os.Symlink(path, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks unavailable", err)
		}
		t.Fatal(err)
	}
	if err := backupLegacy(path, 2, raw); err == nil {
		t.Fatal("accepted a symlink to identical data")
	}
	if target, err := os.Readlink(link); err != nil || target != path {
		t.Fatal("changed the original symlink", err)
	}
}
