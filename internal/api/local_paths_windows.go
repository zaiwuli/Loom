//go:build windows

package api

import (
	"os"
	"syscall"
	"unsafe"
)

var procGetDiskFreeSpaceExW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

func checkDirWritable(target string) bool {
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return false
	}
	return info.Mode().Perm()&0o200 != 0
}

func statFilesystem(target string) (total, free, avail uint64, ok bool) {
	p, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return 0, 0, 0, false
	}
	var freeBytesAvail, totalBytes, totalFreeBytes uint64
	r1, _, _ := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&freeBytesAvail)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFreeBytes)),
	)
	if r1 == 0 {
		return 0, 0, 0, false
	}
	return totalBytes, totalFreeBytes, freeBytesAvail, true
}

func isFUSEPath(target string) bool { return false }
