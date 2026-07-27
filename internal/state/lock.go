package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// ErrHeld is returned by Acquire when another process holds the lock.
var ErrHeld = errors.New("lock is held by another process")

// Meta is what the lock holder writes into its lock file. It is advisory
// data for display and signalling; liveness comes from the flock itself,
// never from these fields (AGENTS.md invariant: never trust a stored PID).
type Meta struct {
	PID       int       `json:"pid"`
	Port      int       `json:"port,omitempty"`
	StartedAt time.Time `json:"started_at"`
	Status    string    `json:"status,omitempty"` // "", or "failed" when the crash breaker trips
}

// Lock is a held flock. It stays held until Release or process death —
// whichever comes first. The kernel handles the second case for free.
type Lock struct {
	Path string
	f    *os.File
}

// Acquire opens (creating if needed) path and takes LOCK_EX|LOCK_NB.
// Returns ErrHeld if a live process already holds it — this doubles as
// mutual exclusion against double-starts.
func Acquire(path string) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrHeld
		}
		return nil, err
	}
	return &Lock{Path: path, f: f}, nil
}

// WriteMeta replaces the lock file's contents with m.
func (l *Lock) WriteMeta(m Meta) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := l.f.Truncate(0); err != nil {
		return err
	}
	if _, err := l.f.WriteAt(b, 0); err != nil {
		return err
	}
	return l.f.Sync()
}

// Release drops the lock. Closing the fd releases the flock.
func (l *Lock) Release() error {
	return l.f.Close()
}

// ReadMeta parses the metadata in a lock file without touching the lock.
func ReadMeta(path string) (Meta, error) {
	var m Meta
	b, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(b, &m)
	return m, err
}

// Probe answers "is the owner of this lock file alive?" by trying to take
// the lock. Acquirable (or absent) means dead, regardless of what the file
// says. On alive, the stored Meta is returned for display.
func Probe(path string) (alive bool, meta Meta, err error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, Meta{}, nil
		}
		return false, Meta{}, err
	}
	defer f.Close()
	// LOCK_SH suffices to detect an exclusive holder without stealing
	// exclusivity from a concurrent Probe.
	if err := unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			m, rerr := ReadMeta(path)
			if rerr != nil {
				m = Meta{}
			}
			return true, m, nil
		}
		return false, Meta{}, err
	}
	return false, Meta{}, nil
}
