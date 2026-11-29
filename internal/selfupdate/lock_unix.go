//go:build unix

package selfupdate

import (
	"errors"
	"syscall"
)

// tryLock takes an exclusive flock on path without waiting (apply protocol
// §7). release is nil when another process holds the lock. Otherwise the
// lock lasts until release runs or the process exits. The raw descriptor has
// no finalizer, so garbage collection never drops the lock during an update,
// and O_CLOEXEC keeps child processes from inheriting it.
func tryLock(path string) (release func(), err error) {
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CREAT|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = syscall.Close(fd)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, nil
		}
		return nil, err
	}
	return func() { _ = syscall.Close(fd) }, nil
}
