//go:build darwin

package main

import "testing"

func TestBeginBackgroundActivity(t *testing.T) {
	token, end := startBackgroundActivity()
	if token == 0 {
		t.Fatal("startBackgroundActivity returned zero activity token")
	}
	if end == nil {
		t.Fatal("startBackgroundActivity returned nil end func")
	}
	// Ending twice must be a safe no-op.
	end()
	end()

	if end := beginBackgroundActivity(); end == nil {
		t.Fatal("beginBackgroundActivity returned nil")
	} else {
		end()
	}
}
