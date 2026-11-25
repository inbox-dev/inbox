package lock

import (
	"path/filepath"
	"testing"
)

func TestExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watcher.lock")
	a, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := Acquire(path); err == nil {
		b.Close()
		t.Fatal("second holder admitted")
	}
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
}
