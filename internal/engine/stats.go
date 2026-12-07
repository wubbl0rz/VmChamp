package engine

import (
	"time"
)

// Usage is what a running machine uses (Backend.Stats).
type Usage struct {
	CPUPercent float64 // of all the machine's CPUs together, 0 to 100
	UsedBytes  int64   // guest memory in use (vm: qemu's on the host)
	LimitBytes int64   // a container's memory limit now (0: none or a vm's)
	Guest      *GuestMem
}

// GuestMem is what a vm guest says of its memory (its balloon's stats);
// nil where it does not.
type GuestMem struct {
	UsedBytes  int64 // neither free nor cache
	CacheBytes int64 // the page cache
}

// statsTimeout bounds each machine's sample of the container backend's
// Stats; a var for tests.
var statsTimeout = 3 * time.Second
