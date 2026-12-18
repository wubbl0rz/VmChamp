package guest

// The clipboard of the desktop on a vm's own screen (vmchamp on macOS):
// vmchamp-gpuview on the host runs vmchamp internal desktop-clip, which
// runs vmchamp-desktop clipboard in the machine over ssh, for as long as
// the window is open. Both ends speak ClipFrames over that one
// connection: the host's text goes in on a paste key (ClipPaste, answered
// ClipOK or ClipErr), the machine's copies (CLIPBOARD, not PRIMARY) come
// out as ClipCopy. The viewer keeps a copy only while its window has the
// keyboard focus; the host's relay refuses what vmchamp-copy refuses.

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// ClipMax is the most bytes of text a ClipFrame carries either way.
const ClipMax = 1 << 20

// ClipErrMax is the most bytes of a ClipErr's message.
const ClipErrMax = 512

// The kinds of ClipFrame.
const (
	ClipPaste byte = 'P' // host -> machine: ID, the text for the clipboard
	ClipOK    byte = 'K' // machine -> host: ID, the paste is in the clipboard
	ClipErr   byte = 'E' // machine -> host: ID, why the paste is not
	ClipCopy  byte = 'C' // machine -> host: the text a program copied
)

// A ClipFrame is a kind byte, ID and the length of Data as 32-bit big
// endian, then Data.
type ClipFrame struct {
	Kind byte
	ID   uint32
	Data []byte
}

// clipHeader is a frame's bytes before Data.
const clipHeader = 9

// WriteClipFrame writes f to w in one write.
func WriteClipFrame(w io.Writer, f ClipFrame) error {
	if len(f.Data) > ClipMax {
		return fmt.Errorf("clipboard: %d bytes, at most %d", len(f.Data), ClipMax)
	}
	b := make([]byte, clipHeader+len(f.Data))
	b[0] = f.Kind
	binary.BigEndian.PutUint32(b[1:], f.ID)
	binary.BigEndian.PutUint32(b[5:], uint32(len(f.Data)))
	copy(b[clipHeader:], f.Data)
	_, err := w.Write(b)
	return err
}

// ReadClipFrame reads one frame from r: io.EOF at a clean end, an error
// for a frame cut short, an unknown kind or more than ClipMax bytes (the
// stream cannot go on then).
func ReadClipFrame(r io.Reader) (ClipFrame, error) {
	var h [clipHeader]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		if err == io.ErrUnexpectedEOF {
			return ClipFrame{}, errors.New("clipboard: a frame cut short")
		}
		return ClipFrame{}, err
	}
	f := ClipFrame{Kind: h[0], ID: binary.BigEndian.Uint32(h[1:])}
	switch f.Kind {
	case ClipPaste, ClipOK, ClipErr, ClipCopy:
	default:
		return ClipFrame{}, fmt.Errorf("clipboard: unknown frame %q", f.Kind)
	}
	n := binary.BigEndian.Uint32(h[5:])
	if n > ClipMax {
		return ClipFrame{}, fmt.Errorf("clipboard: a frame of %d bytes, at most %d", n, ClipMax)
	}
	f.Data = make([]byte, n)
	if _, err := io.ReadFull(r, f.Data); err != nil {
		return ClipFrame{}, errors.New("clipboard: a frame cut short")
	}
	return f, nil
}

// ClipTextOK says whether b may go into a clipboard as text: UTF-8
// without NUL, at most ClipMax bytes.
func ClipTextOK(b []byte) error {
	switch {
	case len(b) > ClipMax:
		return fmt.Errorf("%d bytes, at most %d", len(b), ClipMax)
	case !utf8.Valid(b):
		return errors.New("not UTF-8 text")
	}
	for _, c := range b {
		if c == 0 {
			return errors.New("a NUL byte, not text")
		}
	}
	return nil
}
