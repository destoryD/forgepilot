//go:build linux

package runner

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func listen(path string) (net.Listener, func(), error) {
	dir := filepath.Dir(path)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || dir == "/" {
		return nil, nil, errors.New("runner socket must use an absolute path inside a private directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, nil, err
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return nil, nil, errors.New("runner directory must not contain symlinks")
	}
	guard, err := os.Open(dir)
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (net.Listener, func(), error) { guard.Close(); return nil, nil, err }
	info, err := guard.Stat()
	if err != nil {
		return fail(err)
	}
	uid := uint32(os.Geteuid())
	if !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uid {
		return fail(fmt.Errorf("runner directory must be owned by UID %d with mode 0700", uid))
	}
	// Serialize stale socket cleanup against another runner starting up.
	if err := syscall.Flock(int(guard.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fail(fmt.Errorf("runner socket directory already in use: %w", err))
	}
	old, err := os.Lstat(path)
	if err == nil {
		if old.Mode()&os.ModeSocket == 0 || old.Sys().(*syscall.Stat_t).Uid != uid {
			return fail(errors.New("refusing to replace foreign socket or non-socket path"))
		}
		c, dialErr := net.DialTimeout("unix", path, time.Second)
		if dialErr == nil {
			c.Close()
			return fail(errors.New("runner socket is active"))
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) {
			return fail(dialErr)
		}
		if err = os.Remove(path); err != nil {
			return fail(err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return fail(err)
	}
	if err = os.Chmod(path, 0600); err != nil {
		l.Close()
		return fail(err)
	}
	return l, func() { l.Close(); guard.Close() }, nil
}
