//go:build !windows

package api

import "syscall"

// checkDirWritable uses POSIX W_OK (0x2) instead of creating temp probe files to avoid waking NAS HDDs or writing to FUSE mounts.
func checkDirWritable(target string) bool {
	return syscall.Access(target, 0x2) == nil
}

func statFilesystem(target string) (total, free, avail uint64, ok bool) {
	var fsStat syscall.Statfs_t
	if err := syscall.Statfs(target, &fsStat); err == nil && fsStat.Bsize > 0 {
		bsize := uint64(fsStat.Bsize)
		return fsStat.Blocks * bsize, fsStat.Bfree * bsize, fsStat.Bavail * bsize, true
	}
	return 0, 0, 0, false
}

// isFUSEPath reports whether target resides on a Linux FUSE mount (e.g. CloudDrive2 / rclone).
func isFUSEPath(target string) bool {
	var fsStat syscall.Statfs_t
	if err := syscall.Statfs(target, &fsStat); err == nil {
		return uint64(fsStat.Type) == 0x65735546
	}
	return false
}
