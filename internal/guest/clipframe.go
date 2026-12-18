package guest

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The machine's copies on their way to the host's viewer (vmchamp-plasma
// watch, internal gpu-copy, vmchamp-gpuview --copy) are copy frames
// (not clipwire.go's ClipFrames of a Mac vm's screen): a line
// with the length in bytes, then the text (UTF-8, no NUL, at most
// PlasmaPasteMax bytes); a line "-" is a copy that is no text (an image,
// nothing, too long), which the host leaves out.

// copyLineMax is the longest frame line ReadCopyFrame reads.
const copyLineMax = 15

// WriteCopyFrame writes b as a frame; nil writes "-".
func WriteCopyFrame(w io.Writer, b []byte) error {
	if b == nil {
		_, err := io.WriteString(w, "-\n")
		return err
	}
	_, err := io.WriteString(w, strconv.Itoa(len(b))+"\n"+string(b))
	return err
}

// ReadCopyFrame reads a frame; nil for "-". io.EOF at the end before a
// frame; an error for anything not a frame.
func ReadCopyFrame(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		c, err := r.ReadByte()
		if err != nil {
			if err == io.EOF && len(line) == 0 {
				return nil, io.EOF
			}
			return nil, errors.New("copy: a frame cut off")
		}
		if c == '\n' {
			break
		}
		// The machine's: a line without end must not grow the host.
		if len(line) == copyLineMax {
			return nil, fmt.Errorf("copy: not a frame: %.40q", line)
		}
		line = append(line, c)
	}
	if string(line) == "-" {
		return nil, nil
	}
	n, err := strconv.Atoi(string(line))
	if err != nil || strings.Trim(string(line), "0123456789") != "" || n > PlasmaPasteMax {
		return nil, fmt.Errorf("copy: not a frame: %.40q", line)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, errors.New("copy: a frame cut off")
	}
	return b, nil
}

// ClipText is b if it is a copy the host takes (ClipFrame's text), else
// nil.
func ClipText(b []byte) []byte {
	if len(b) == 0 || len(b) > PlasmaPasteMax || !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0 {
		return nil
	}
	return b
}
