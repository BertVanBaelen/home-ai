package gateway

import "syscall"

func checkSpace(dir string, size int64) error {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return err
	}
	if stat.Bavail*uint64(stat.Bsize) < uint64(size)+(32<<20) {
		return syscall.ENOSPC
	}
	return nil
}
