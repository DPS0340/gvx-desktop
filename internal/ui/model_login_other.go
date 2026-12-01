//go:build !darwin

package ui

func setDarwinBundleLoginItem(args ...string) (bool, error) { return false, nil }
