package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Fumi saves a file another process is reading, as fumi's commands do.
func TestSaveWhileRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), fileName)
	if err := writeJSON(path, "old"); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(50*time.Millisecond, func() { f.Close() })
	if err := writeJSON(path, "new"); err != nil {
		t.Fatalf("saving while it is read: %v", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != `"new"` {
		t.Errorf("saved %q, %v", b, err)
	}
}

// A command reads a file Fumi saves again and again meanwhile.
func TestReadWhileSaved(t *testing.T) {
	path := filepath.Join(t.TempDir(), fileName)
	if err := writeJSON(path, 0); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Go(func() {
		for i := 1; ; i++ {
			select {
			case <-done:
				return
			default:
			}
			if err := writeJSON(path, i); err != nil {
				t.Errorf("save %d: %v", i, err)
				return
			}
		}
	})
	for i := range 500 {
		b, err := ReadFile(path)
		if err != nil {
			t.Errorf("read %d: %v", i, err)
			break
		}
		var n int
		if _, err := fmt.Sscan(string(b), &n); err != nil {
			t.Errorf("read %d: %q", i, b)
			break
		}
	}
	close(done)
	wg.Wait()
}
