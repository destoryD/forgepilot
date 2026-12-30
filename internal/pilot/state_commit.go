package pilot

import (
	"errors"
	"fmt"
	"io"
	"os"

	"forgepilot/internal/observability"
)

// The caller owns the mode lock. A leftover copy can mean either side of a
// rename was interrupted. Never resume paid work by guessing which one won.
func checkStateCommit(path string) error {
	_, err := os.Lstat(path + ".precommit")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check state .precommit: %w", err)
	}
	observability.Record(observability.StateCommitPending)
	return errors.New("unresolved state .precommit file: keep both snapshots and restore a verified backup before starting")
}

// Prefer an exclusive hard link so a save does not routinely copy the entire
// previous state. Mounted filesystems without hard links can use a private copy.
func preserveSnapshot(path, previous string) error {
	if err := os.Link(path, previous); err == nil || errors.Is(err, os.ErrExist) {
		return err
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(previous, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = io.Copy(dst, src); err == nil {
		err = dst.Sync()
	}
	if closing := dst.Close(); err == nil {
		err = closing
	}
	if err != nil {
		return errors.Join(err, os.Remove(previous))
	}
	return nil
}

// The new file is already synced. Persist a recovery point before making the
// replacement visible. Failure after rename must undo the visible change as
// well as freezing this process. If undo fails, leave the startup guard in place.
func commitSnapshot(next, path string, syncDir func(string) error) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		// The first save during Open has no existing queue to preserve.
		if err := checkStateCommit(path); err != nil {
			return err
		}
		if err := os.Rename(next, path); err != nil {
			return err
		}
		if err := syncDir(path); err != nil {
			return errors.Join(err, os.Remove(path), syncDir(path))
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("state must be a regular file")
	}
	previous := path + ".precommit"
	if err := preserveSnapshot(path, previous); err != nil {
		return err
	}
	if err := syncDir(path); err != nil {
		return errors.Join(err, os.Remove(previous), syncDir(path))
	}
	if err := os.Rename(next, path); err != nil {
		return errors.Join(err, os.Remove(previous), syncDir(path))
	}
	if err = syncDir(path); err == nil {
		err = os.Remove(previous)
	}
	if err == nil {
		// The primary is durable and its recovery link is gone. A failure
		// syncing the unlink can only resurrect the startup guard on crash.
		// Reporting a rejected operation here could trigger a duplicate.
		if syncDir(path) != nil {
			observability.Record(observability.StateCleanupSyncFailed)
		}
		return nil
	}
	if rollback := os.Rename(previous, path); rollback != nil {
		return errors.Join(err, fmt.Errorf("restore .precommit: %w", rollback))
	}
	return errors.Join(err, syncDir(path))
}
