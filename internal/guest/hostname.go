// Package guest holds the tools that run in a machine from the guest
// binary (the host's own vmchamp), so they update without a new base.
package guest

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Root is the root of the files the tools read and write; tests change it.
var Root = "/"

// sethostname sets the kernel's hostname; a var for tests.
var sethostname = setKernelHostname

// HostnameFile is plan's hostnameFile: the hostname Setup recorded.
const HostnameFile = "/etc/vmchamp/hostname"

// Hostname is `vmchamp internal guest hostname`: it puts the recorded
// hostname (HostnameFile, if any) into /etc/hostname, the kernel and
// /etc/hosts, so that sudo and others resolve it.
func Hostname(out io.Writer) error {
	b, err := os.ReadFile(path(HostnameFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	n := strings.TrimSpace(string(b))
	if n == "" {
		return nil
	}
	if strings.ContainsAny(n, " \t\n/") {
		return fmt.Errorf("%s: bad hostname %q", HostnameFile, n)
	}
	if err := os.WriteFile(path("/etc/hostname"), []byte(n+"\n"), 0o644); err != nil {
		return err
	}
	cur, _ := os.ReadFile(path("/proc/sys/kernel/hostname"))
	if strings.TrimSpace(string(cur)) != n {
		if err := sethostname(n); err != nil {
			return fmt.Errorf("sethostname %s: %w", n, err)
		}
	}
	hosts := path("/etc/hosts")
	b, err = os.ReadFile(hosts)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !hostsHas(b, n) {
		f, err := os.OpenFile(hosts, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
		if err != nil {
			return err
		}
		if len(b) > 0 && b[len(b)-1] != '\n' {
			f.WriteString("\n")
		}
		_, err = fmt.Fprintf(f, "127.0.1.1\t%s\n", n)
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "vmchamp internal guest hostname: %s\n", n)
	return nil
}

// hostsHas tells whether a line of hosts names n (after its address).
func hostsHas(hosts []byte, n string) bool {
	sc := bufio.NewScanner(bytes.NewReader(hosts))
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		f := strings.Fields(line)
		for i := 1; i < len(f); i++ {
			if f[i] == n {
				return true
			}
		}
	}
	return false
}

// path is p under Root.
func path(p string) string { return filepath.Join(Root, p) }
