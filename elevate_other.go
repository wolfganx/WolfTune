//go:build !windows

package main

func ensureAdmin() bool { return false }
