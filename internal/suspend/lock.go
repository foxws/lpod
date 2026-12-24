package suspend

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// lockPoll is how often Lock looks whether the lock is free.
const lockPoll = 50 * time.Millisecond

// lockFile is the file whose lock goes with the state at path.
func lockFile(path string) string {
	return path + ".lock"
}

// Lock waits until no other command changes the suspend of the application
// whose state is at path, or what it paused, and returns what lets the next
// one go. The ticks of its timer, the wakes of its visits, and "suspend
// enable", "suspend disable", "APP down" and "APP remove" take turns with it,
// so a tick never pauses what one of the others just started or stopped. It
// gives up when ctx ends.
func Lock(ctx context.Context, path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}

	for {
		file, err := tryLock(lockFile(path))
		if err != nil {
			return nil, err
		}

		// Closing the file lets the lock go...
		if file != nil {
			return func() { _ = file.Close() }, nil
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("suspend is still pausing or starting containers: %w", ctx.Err())
		case <-time.After(lockPoll):
		}
	}
}

// tryLock opens and locks the file at path, or returns nil when another
// command has the lock, or removed the file since it was opened (forget): a
// lock on that one keeps nobody out.
func tryLock(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}

	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		_ = file.Close()

		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
			return nil, nil
		}

		return nil, err
	}

	locked, err := file.Stat()
	if err != nil {
		_ = file.Close()

		return nil, err
	}

	if there, err := os.Stat(path); err != nil || !os.SameFile(locked, there) {
		_ = file.Close()

		return nil, nil
	}

	return file, nil
}

// forget removes the state at path and its lock file, once suspend is off.
// The caller has the lock.
func forget(path string) error {
	if err := Clear(path); err != nil {
		return err
	}

	if err := os.Remove(lockFile(path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	return nil
}
