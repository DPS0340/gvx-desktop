//go:build darwin

package main

import "testing"

func TestBeginBackgroundActivity(t *testing.T) {
	end := beginBackgroundActivity()
	if end == nil {
		t.Fatal("beginBackgroundActivity returned nil")
	}
	// Ending twice must be a safe no-op.
	end()
	end()
}
