package main

import (
	"os"
	"syscall"
	"testing"
)

func TestUsable(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if !usable(syscall.Handle(w.Fd())) {
		t.Error("a pipe is not usable")
	}
	h := syscall.Handle(r.Fd())
	r.Close()
	if usable(h) {
		t.Error("a closed handle is usable")
	}
}
