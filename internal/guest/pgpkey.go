package guest

// The fingerprints of an OpenPGP key file, for the feature install's
// repositories: a key is taken only if it is the one the feature pins.
// Just enough of RFC 4880/9580 for that (armor, packet framing, the
// fingerprint of v4 and v6 public keys), no signatures.

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// keyFingerprints are the fingerprints of the primary keys in b, an
// armored or binary OpenPGP key file, upper case hex; armored reports
// which it was.
func keyFingerprints(b []byte) (fprs []string, armored bool, err error) {
	if bytes.Contains(b, []byte("-----BEGIN PGP PUBLIC KEY BLOCK-----")) {
		if b, err = dearmor(b); err != nil {
			return nil, true, err
		}
		armored = true
	}
	for len(b) > 0 {
		tag, body, rest, err := nextPacket(b)
		if err != nil {
			return nil, armored, err
		}
		b = rest
		if tag != 6 { // public key; subkeys (14) belong to it
			continue
		}
		fp, err := fingerprint(body)
		if err != nil {
			return nil, armored, err
		}
		fprs = append(fprs, fp)
	}
	if len(fprs) == 0 {
		return nil, armored, errors.New("no public key in it")
	}
	return fprs, armored, nil
}

// dearmor is the binary of the first public key block in b.
func dearmor(b []byte) ([]byte, error) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	state := 0 // 0 before the block, 1 its headers, 2 its data
	var data strings.Builder
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		switch {
		case state == 0 && l == "-----BEGIN PGP PUBLIC KEY BLOCK-----":
			state = 1
		case state == 1 && l == "":
			state = 2
		case state == 1 && !strings.Contains(l, ":"):
			// No headers: this line is data already.
			state = 2
			data.WriteString(l)
		case state == 2 && strings.HasPrefix(l, "-----END PGP PUBLIC KEY BLOCK-----"):
			return base64.StdEncoding.DecodeString(data.String())
		case state == 2 && strings.HasPrefix(l, "="): // the CRC
		case state == 2:
			data.WriteString(l)
		}
	}
	return nil, errors.New("armored key without its end")
}

// nextPacket splits the first packet off b.
func nextPacket(b []byte) (tag int, body, rest []byte, err error) {
	bad := errors.New("not an OpenPGP key (bad packet)")
	if len(b) < 2 || b[0]&0x80 == 0 {
		return 0, nil, nil, bad
	}
	var n, hdr int
	if b[0]&0x40 != 0 { // new format
		tag = int(b[0] & 0x3f)
		switch l := b[1]; {
		case l < 192:
			n, hdr = int(l), 2
		case l < 224:
			if len(b) < 3 {
				return 0, nil, nil, bad
			}
			n, hdr = (int(l)-192)<<8+int(b[2])+192, 3
		case l == 255:
			if len(b) < 6 {
				return 0, nil, nil, bad
			}
			n, hdr = int(binary.BigEndian.Uint32(b[2:6])), 6
		default: // partial lengths: not in key files
			return 0, nil, nil, bad
		}
	} else {
		tag = int(b[0]>>2) & 0x0f
		switch b[0] & 3 {
		case 0:
			n, hdr = int(b[1]), 2
		case 1:
			if len(b) < 3 {
				return 0, nil, nil, bad
			}
			n, hdr = int(binary.BigEndian.Uint16(b[1:3])), 3
		case 2:
			if len(b) < 5 {
				return 0, nil, nil, bad
			}
			n, hdr = int(binary.BigEndian.Uint32(b[1:5])), 5
		default:
			return 0, nil, nil, bad
		}
	}
	if n < 0 || hdr+n > len(b) {
		return 0, nil, nil, bad
	}
	return tag, b[hdr : hdr+n], b[hdr+n:], nil
}

// fingerprint is a public key packet's: v4 SHA-1, v6 SHA-256.
func fingerprint(body []byte) (string, error) {
	if len(body) == 0 {
		return "", errors.New("empty key packet")
	}
	switch body[0] {
	case 4:
		h := sha1.New()
		h.Write([]byte{0x99, byte(len(body) >> 8), byte(len(body))})
		h.Write(body)
		return fmt.Sprintf("%X", h.Sum(nil)), nil
	case 6:
		h := sha256.New()
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(len(body)))
		h.Write([]byte{0x9b})
		h.Write(l[:])
		h.Write(body)
		return fmt.Sprintf("%X", h.Sum(nil)), nil
	}
	return "", fmt.Errorf("key version %d not supported", body[0])
}

// checkKey says whether key file b holds exactly the key fpr (and its
// subkeys), nothing else.
func checkKey(b []byte, fpr string) (armored bool, err error) {
	fprs, armored, err := keyFingerprints(b)
	if err != nil {
		return armored, err
	}
	for _, f := range fprs {
		if f != fpr {
			return armored, fmt.Errorf("the key file has key %s, not the pinned %s", f, fpr)
		}
	}
	return armored, nil
}
