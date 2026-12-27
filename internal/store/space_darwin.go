package store

import "golang.org/x/sys/unix"

func allocationUnit(stat *unix.Statfs_t) int64 { return int64(stat.Bsize) }
