package guest

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"golang.org/x/sys/unix"
)

// netWait is how long askBridge waits for the host's answer.
var netWait = 12 * time.Second

// askBridge sends a net request to the host's bridge as vmchamp-open does:
// a line into --serve's FIFO, the answer from a FIFO of its own. Without
// a bridge it fails at once with ErrNoBridge. proto and target are a
// test's; for an ask (bridge.NetAsk) the rule and the why.
func askBridge(what, proto, target string) (string, error) {
	dir, err := bridgeDir()
	if err != nil {
		return "", err
	}
	id := strconv.Itoa(os.Getpid())
	line := bridge.Prefix + "net " + what + " "
	switch what {
	case bridge.NetTest:
		line += proto + " " + base64.StdEncoding.EncodeToString([]byte(target)) + " "
	case bridge.NetAsk:
		// proto is the rule, target the why.
		why := "-"
		if target != "" {
			why = base64.StdEncoding.EncodeToString([]byte(target))
		}
		line += base64.StdEncoding.EncodeToString([]byte(proto)) + " " + why + " "
	}
	line += id + "\n"
	if len(line) > bridge.MaxLine {
		return "", errors.New("the request is too long")
	}
	r := filepath.Join(dir, "r."+id)
	os.Remove(r)
	if err := unix.Mkfifo(r, 0o600); err != nil {
		return "", fmt.Errorf("cannot create %s: %v", r, err)
	}
	defer os.Remove(r)
	// Read and write: no EOF before the answer, and no wait to open it.
	rfd, err := unix.Open(r, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", fmt.Errorf("cannot open %s: %v", r, err)
	}
	rf := os.NewFile(uintptr(rfd), r)
	defer rf.Close()
	// Without a reader (no --serve) the open fails at once: ENXIO.
	wfd, err := unix.Open(filepath.Join(dir, filepath.Base(bridge.FIFO)), unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", ErrNoBridge
	}
	_, err = unix.Write(wfd, []byte(line))
	unix.Close(wfd)
	if err != nil {
		return "", ErrNoBridge
	}
	rf.SetReadDeadline(time.Now().Add(netWait))
	var got []byte
	buf := make([]byte, 64<<10)
	for !bytes.Contains(got, []byte("\n")) {
		n, err := rf.Read(buf)
		got = append(got, buf[:n]...)
		if len(got) > 2*bridge.MaxNetAnswer {
			return "", errors.New("the host's answer is too long")
		}
		if err != nil {
			return "", errors.New("the host does not answer; run vmchamp start there")
		}
	}
	l, _, _ := bytes.Cut(got, []byte("\n"))
	return netAnswer(string(l), id)
}

// netAnswer is what the answer line l to request id says.
func netAnswer(l, id string) (string, error) {
	rest, ok := strings.CutPrefix(l, bridge.Prefix+"done "+id+" ")
	if !ok {
		return "", errors.New("unexpected answer from the host")
	}
	kind, enc, _ := strings.Cut(rest, " ")
	b, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", errors.New("unexpected answer from the host")
	}
	switch kind {
	case "ok":
		return string(b), nil
	case "err":
		return "", errors.New(strings.Map(func(r rune) rune {
			if r < ' ' || r == 0x7f {
				return -1
			}
			return r
		}, string(b)))
	}
	return "", errors.New("unexpected answer from the host")
}

// bridgeDir is the dir of --serve's FIFO under the runtime dir: it must be
// the caller's, mode 0700, no symlink, with the FIFO in it; else
// ErrNoBridge.
func bridgeDir() (string, error) {
	uid := os.Geteuid()
	rt := os.Getenv("XDG_RUNTIME_DIR")
	if !filepath.IsAbs(rt) {
		rt = "/run/user/" + strconv.Itoa(uid)
	}
	dir := filepath.Join(rt, filepath.Dir(bridge.FIFO))
	var st unix.Stat_t
	if unix.Lstat(dir, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || int(st.Uid) != uid || st.Mode&0o777 != 0o700 {
		return "", ErrNoBridge
	}
	if unix.Lstat(filepath.Join(dir, filepath.Base(bridge.FIFO)), &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFIFO || int(st.Uid) != uid {
		return "", ErrNoBridge
	}
	return dir, nil
}
