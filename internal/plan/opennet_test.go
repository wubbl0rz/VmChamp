package plan

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
)

// --serve passes on vmchamp-info filter's net requests (base64 in
// them), and drops those with other characters.
func TestOpenScriptServeNet(t *testing.T) {
	t.Parallel()
	for name, shell := range openShells(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newOpenEnv(t, shell)
			s := e.serve()
			fifo := filepath.Join(e.run, bridge.FIFO)
			test := bridge.Prefix + "net test tcp " + base64.StdEncoding.EncodeToString([]byte("https://x.org/?a")) + " 12"
			for _, l := range []string{
				bridge.Prefix + "net rules 'x' 12",
				bridge.Prefix + "net rules 11",
				bridge.Prefix + "net blocked $(id) 12",
				test,
			} {
				f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				f.WriteString(l + "\n")
				f.Close()
			}
			if got := s.next(t); got != bridge.Prefix+"net rules 11" {
				t.Errorf("first: %q", got)
			}
			if got := s.next(t); got != test {
				t.Errorf("second: %q", got)
			}
			s.none(t)
		})
	}
}
