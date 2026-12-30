package engine

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

// virtiofsdMaxFiles is what virtiofsd raises its limit of open files to
// where it may, else it takes the user's hard limit.
const virtiofsdMaxFiles = 1_000_000

// virtiofsdFull is what virtiofsd logs, once in its life, when it has no
// open file left for the guest; the guest then gets ENFILE for every file
// it has not cached.
const virtiofsdFull = "No more file descriptors available to the guest"

// fullShares are the guest's paths of the shares of s whose virtiofsd ran
// out of open files since the machine started. run is its runtime dir.
func (s *vmState) fullShares(run string) []string {
	var full []string
	for i, m := range s.Mounts {
		if logSays(filepath.Join(run, "virtiofsd-vol"+strconv.Itoa(i)+".log"), virtiofsdFull) {
			full = append(full, m.Guest)
		}
	}
	return full
}

// logSays tells whether the first MiB of the log at path has text.
func logSays(path, text string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 1<<20))
	return bytes.Contains(b, []byte(text))
}
