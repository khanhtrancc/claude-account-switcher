package main

import (
	"runtime"
	"strings"
	"testing"
)

func TestHoldAwakeReleases(t *testing.T) {
	ran := fakePrograms(t, nil)
	for range 2 {
		free, err := holdAwake("claude-account-switcher test")
		if err != nil {
			t.Fatal(err)
		}
		free()
	}
	if runtime.GOOS == "darwin" {
		if got := ran(); len(got) != 2 || !strings.HasPrefix(got[0], "caffeinate -i -w ") {
			t.Fatalf("ran %q, want caffeinate twice", got)
		}
	}
}

func TestStayAwakeFreesOnce(t *testing.T) {
	f := fakeApp(t)
	free := stayAwake()
	free()
	free()
	if holds, frees := f.awake(); holds != 1 || frees != 1 {
		t.Fatalf("held %d and freed %d times, want once each", holds, frees)
	}
}
