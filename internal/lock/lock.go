// Package lock ensures a single process owns the WhatsApp connection.
package lock

import (
	"errors"
	"os"
	"syscall"
)

var ErrHeld = errors.New("another wawow process owns the WhatsApp connection (is the daemon running?)")

type Lock struct{ f *os.File }

// TryAcquire takes an exclusive, non-blocking flock on path.
func TryAcquire(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrHeld
		}
		return nil, err
	}
	return &Lock{f: f}, nil
}

// Held reports whether some process currently holds the lock.
func Held(path string) bool {
	l, err := TryAcquire(path)
	if err != nil {
		return errors.Is(err, ErrHeld)
	}
	l.Release()
	return false
}

func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	_ = l.f.Close()
	l.f = nil
}
