//go:build !windows

package main

func isAdmin() bool                               { return true }
func freeSpace(drive string) (free, total uint64) { return 0, 0 }
