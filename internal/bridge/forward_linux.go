package bridge

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
)

// listening tells whether something listens on 127.0.0.1:port, by the
// kernel's table of TCP sockets (local address in hex, the IP in host
// byte order; state 0A is LISTEN).
func listening(port int) bool {
	b, err := os.ReadFile("/proc/net/tcp")
	if err != nil {
		return false
	}
	ip := binary.NativeEndian.Uint32([]byte{127, 0, 0, 1})
	want := fmt.Sprintf("%08X:%04X", ip, port)
	for _, l := range strings.Split(string(b), "\n")[1:] {
		if f := strings.Fields(l); len(f) > 3 && f[1] == want && f[3] == "0A" {
			return true
		}
	}
	return false
}
