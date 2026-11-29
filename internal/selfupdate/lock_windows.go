//go:build windows

package selfupdate

import (
	"errors"
	"syscall"
)

// errSharingViolation is ERROR_SHARING_VIOLATION: an open handle refuses to
// share the file.
const errSharingViolation syscall.Errno = 32

// tryLock opens path without sharing it, which locks it exclusively, without
// waiting (apply protocol §7). release is nil when another process holds the
// lock. Otherwise the lock lasts until release runs or the process exits. The
// raw handle has no finalizer, so garbage collection never drops the lock
// during an update, and child processes do not inherit it.
func tryLock(path string) (release func(), err error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
		syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, errSharingViolation) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return func() { _ = syscall.CloseHandle(h) }, nil
}
