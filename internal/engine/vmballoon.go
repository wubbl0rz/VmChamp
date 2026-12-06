package engine

import (
	"context"
	"errors"
	"path/filepath"
	"time"
)

// balloonID is the virtio-balloon's id (VMSpec.Balloon): its QOM path is
// /machine/peripheral/<balloonID>.
const balloonID = "balloon0"

// balloonStats is the balloon's guest-stats property: the guest's
// numbers in bytes, -1 those it does not give; last-update 0 before the
// first.
type balloonStats struct {
	Stats      map[string]int64 `json:"stats"`
	LastUpdate int64            `json:"last-update"`
}

// guestMem is what s says, nil if it says nothing (yet).
func (s balloonStats) guestMem() *GuestMem {
	total, free, cache := s.Stats["stat-total-memory"], s.Stats["stat-free-memory"], s.Stats["stat-disk-caches"]
	if s.LastUpdate == 0 || total <= 0 || free < 0 || cache < 0 || free+cache > total {
		return nil
	}
	return &GuestMem{UsedBytes: total - free - cache, CacheBytes: cache}
}

// vmGuestMem asks the qemu of runtime dir run for the guest's memory, on
// its stats QMP socket (statsQMPFile).
func vmGuestMem(ctx context.Context, run string) (*GuestMem, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	q, err := dialQMP(ctx, filepath.Join(run, statsQMPFile))
	if err != nil {
		return nil, err
	}
	defer q.Close()
	var st balloonStats
	if err := q.Execute(ctx, "qom-get", map[string]any{"path": "/machine/peripheral/" + balloonID, "property": "guest-stats"}, &st); err != nil {
		return nil, err
	}
	g := st.guestMem()
	if g == nil {
		return nil, errors.New("no guest stats yet")
	}
	return g, nil
}
