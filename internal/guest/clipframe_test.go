package guest

import (
	"bufio"
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestCopyFrames(t *testing.T) {
	var b bytes.Buffer
	for _, s := range [][]byte{[]byte("a"), nil, []byte("zwei\nzeilen"), {}} {
		if err := WriteCopyFrame(&b, s); err != nil {
			t.Fatal(err)
		}
	}
	if got := b.String(); got != "1\na-\n11\nzwei\nzeilen0\n" {
		t.Errorf("frames %q", got)
	}
	r := bufio.NewReader(&b)
	for _, want := range []string{"a", "", "zwei\nzeilen", ""} {
		got, err := ReadCopyFrame(r)
		if err != nil || string(got) != want {
			t.Errorf("frame %q, %v; want %q", got, err, want)
		}
	}
	if _, err := ReadCopyFrame(r); err != io.EOF {
		t.Errorf("at the end: %v, want EOF", err)
	}
	for _, bad := range []string{"x\n", "5\nab", "-3\n", "2000000\n", "3"} {
		if _, err := ReadCopyFrame(bufio.NewReader(strings.NewReader(bad))); err == nil || err == io.EOF {
			t.Errorf("%q: %v, want an error", bad, err)
		}
	}
	for s, ok := range map[string]bool{"text": true, "": false, "a\x00b": false, "a\xff": false, strings.Repeat("a", PlasmaPasteMax): true, strings.Repeat("a", PlasmaPasteMax+1): false} {
		if (ClipText([]byte(s)) != nil) != ok {
			t.Errorf("ClipText(%.20q...) taken: %v, want %v", s, !ok, ok)
		}
	}
}
