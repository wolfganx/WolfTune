//go:build windows

package main

import (
	"os/exec"
	"syscall"
	"unsafe"
)

func isAdmin() bool {
	return exec.Command("net", "session").Run() == nil
}

func freeSpace(drive string) (free, total uint64) {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	proc := kernel32.NewProc("GetDiskFreeSpaceExW")
	p, _ := syscall.UTF16PtrFromString(drive + `\`)
	var avail, tot, totFree uint64
	proc.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&avail)),
		uintptr(unsafe.Pointer(&tot)), uintptr(unsafe.Pointer(&totFree)))
	return avail, tot
}
