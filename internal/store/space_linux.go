package store

import "golang.org/x/sys/unix"

// Linux counts available blocks in filesystem fragments, which can be
// smaller than the preferred I/O size.
func allocationUnit(stat *unix.Statfs_t) int64 {
	if stat.Frsize > 0 {
		return int64(stat.Frsize)
	}
	return int64(stat.Bsize)
}
