package nfsserve

import (
	"io/fs"
	"strconv"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/nfs3"
)

type nameInfo string

func (n nameInfo) Name() string       { return string(n) }
func (n nameInfo) Size() int64        { return 0 }
func (n nameInfo) Mode() fs.FileMode  { return 0 }
func (n nameInfo) ModTime() time.Time { return time.Time{} }
func (n nameInfo) IsDir() bool        { return false }
func (n nameInfo) Sys() any           { return nil }

// A directory listed again and again with new contents keeps at most 256
// listings in memory, not one per handle the cache may hold.
func TestVerifierLimit(t *testing.T) {
	c := cachingHandler(&handler{}).(nfs3.CachingHandler)
	ids := make([]uint64, 1000)
	for i := range ids {
		ids[i] = c.VerifierFor("/d", []fs.FileInfo{nameInfo(strconv.Itoa(i))})
	}
	kept := 0
	for _, id := range ids {
		if c.DataForVerifier("/d", id) != nil {
			kept++
		}
	}
	if kept > 256 {
		t.Errorf("%d listings kept, want at most 256", kept)
	}
	if c.DataForVerifier("/d", ids[len(ids)-1]) == nil {
		t.Error("the newest listing is gone")
	}
}
