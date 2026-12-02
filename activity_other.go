//go:build !darwin

package main

func beginBackgroundActivity() func() { return func() {} }
