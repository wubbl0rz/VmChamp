package fork

import (
	"bufio"
	"io"
	"strings"
	"testing"
)

// endless is a peer that sends 'a' and never a newline; read counts what
// was taken from it.
type endless struct{ read int }

func (e *endless) Read(p []byte) (int, error) {
	if e.read >= 1<<20 {
		return 0, io.EOF
	}
	for i := range p {
		p[i] = 'a'
	}
	e.read += len(p)
	return len(p), nil
}

// A hello line with no end is refused after a few bytes, not read on.
func TestReadHelloEndless(t *testing.T) {
	e := &endless{}
	_, err := readHello(bufio.NewReader(e))
	if err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("err %v, want too long", err)
	}
	if e.read > 64<<10 {
		t.Errorf("read %d bytes of the endless line", e.read)
	}
	n, err := readHello(bufio.NewReader(strings.NewReader(Magic + " 7\n")))
	if err != nil || n != 7 {
		t.Errorf("a good hello: %d, %v", n, err)
	}
}
