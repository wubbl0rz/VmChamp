package engine

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

type tarEntry struct {
	h    tar.Header
	data string
}

func makeTar(t *testing.T, es []tarEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, e := range es {
		h := e.h
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(e.data))
		}
		if h.ModTime.IsZero() {
			h.ModTime = time.Unix(1700000000, 0)
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if e.data != "" {
			if _, err := tw.Write([]byte(e.data)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type cpioEntry struct {
	ino, mode, uid, gid, nlink, rmaj, rmin uint32
	name, data                             string
}

// readCpio parses a newc archive, checking alignment and the trailer.
func readCpio(t *testing.T, b []byte) []cpioEntry {
	t.Helper()
	var out []cpioEntry
	off := 0
	align := func() { off = (off + 3) &^ 3 }
	for {
		if off+110 > len(b) || string(b[off:off+6]) != "070701" {
			t.Fatalf("bad header at %d", off)
		}
		f := make([]uint32, 13)
		for i := range f {
			v, err := strconv.ParseUint(string(b[off+6+8*i:off+14+8*i]), 16, 32)
			if err != nil {
				t.Fatal(err)
			}
			f[i] = uint32(v)
		}
		off += 110
		name := string(b[off : off+int(f[11])-1])
		if b[off+int(f[11])-1] != 0 {
			t.Fatalf("%s: name not NUL-terminated", name)
		}
		off += int(f[11])
		align()
		data := string(b[off : off+int(f[6])])
		off += int(f[6])
		align()
		if name == "TRAILER!!!" {
			if off != len(b) {
				t.Fatalf("%d bytes after trailer", len(b)-off)
			}
			return out
		}
		out = append(out, cpioEntry{ino: f[0], mode: f[1], uid: f[2], gid: f[3], nlink: f[4], rmaj: f[9], rmin: f[10], name: name, data: data})
	}
}

func TestCpioFromTar(t *testing.T) {
	tb := makeTar(t, []tarEntry{
		{h: tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755}},
		{h: tar.Header{Name: "./etc/", Typeflag: tar.TypeDir, Mode: 0o750, Uid: 0, Gid: 4}},
		{h: tar.Header{Name: "./etc/passwd", Typeflag: tar.TypeReg, Mode: 0o644}, data: "root:x:0:0\n"},
		{h: tar.Header{Name: "usr/bin/sudo", Typeflag: tar.TypeReg, Mode: 0o4755, Uid: 0, Gid: 0}, data: "abc"},
		{h: tar.Header{Name: "usr/bin/sudoedit", Typeflag: tar.TypeLink, Linkname: "usr/bin/sudo"}},
		{h: tar.Header{Name: "lib", Typeflag: tar.TypeSymlink, Linkname: "usr/lib"}},
		{h: tar.Header{Name: "dev/null", Typeflag: tar.TypeChar, Mode: 0o666, Devmajor: 1, Devminor: 3}},
		{h: tar.Header{Name: "dev/sda", Typeflag: tar.TypeBlock, Mode: 0o660, Gid: 6, Devmajor: 8}},
		{h: tar.Header{Name: "run/fifo", Typeflag: tar.TypeFifo, Mode: 0o600}},
		{h: tar.Header{Name: "home/u/f", Typeflag: tar.TypeReg, Mode: 0o600, Uid: 1000, Gid: 1000, PAXRecords: map[string]string{"SCHILY.xattr.user.x": "y"}}, data: "12345"},
	})
	var out bytes.Buffer
	c := NewCpioWriter(&out)
	if err := c.AddTarExcept(func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(tb)), nil }, nil); err != nil {
		t.Fatal(err)
	}
	// lib is a symlink: no dir "lib" must be made for lib/modules.
	if err := c.AddFile("lib/modules/1.0/a.ko", 0o644, []byte("ko")); err != nil {
		t.Fatal(err)
	}
	if err := c.AddFile("/init", 0o755, []byte("#!init")); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	es := readCpio(t, out.Bytes())
	got := map[string]cpioEntry{}
	var names []string
	for _, e := range es {
		if _, dup := got[e.name]; dup {
			t.Errorf("duplicate %s", e.name)
		}
		got[e.name] = e
		names = append(names, e.name)
	}
	want := "etc etc/passwd usr usr/bin usr/bin/sudo usr/bin/sudoedit lib dev dev/null dev/sda run run/fifo home home/u home/u/f lib/modules lib/modules/1.0 lib/modules/1.0/a.ko init"
	if s := strings.Join(names, " "); s != want {
		t.Errorf("names\n got %s\nwant %s", s, want)
	}
	check := func(name string, mode, uid, gid uint32, data string) {
		t.Helper()
		e := got[name]
		if e.mode != mode || e.uid != uid || e.gid != gid || e.data != data {
			t.Errorf("%s: mode %o uid %d gid %d data %q", name, e.mode, e.uid, e.gid, e.data)
		}
	}
	check("etc", 0o40750, 0, 4, "")
	check("etc/passwd", 0o100644, 0, 0, "root:x:0:0\n")
	check("usr", 0o40755, 0, 0, "")
	check("usr/bin/sudo", 0o104755, 0, 0, "abc")
	check("usr/bin/sudoedit", 0o100000, 0, 0, "") // a link: the target has mode and data
	check("lib", 0o120000, 0, 0, "usr/lib")
	check("dev/null", 0o20666, 0, 0, "")
	check("dev/sda", 0o60660, 0, 6, "")
	check("run/fifo", 0o10600, 0, 0, "")
	check("home/u/f", 0o100600, 1000, 1000, "12345")
	check("init", 0o100755, 0, 0, "#!init")
	if e := got["dev/null"]; e.rmaj != 1 || e.rmin != 3 {
		t.Errorf("dev/null rdev %d:%d", e.rmaj, e.rmin)
	}
	if s, l := got["usr/bin/sudo"], got["usr/bin/sudoedit"]; s.ino != l.ino || s.nlink != 2 || l.nlink != 2 {
		t.Errorf("hardlink: ino %d/%d nlink %d/%d", s.ino, l.ino, s.nlink, l.nlink)
	}
	inos := map[uint32]string{}
	for _, e := range es {
		if o, ok := inos[e.ino]; ok && e.name != "usr/bin/sudoedit" {
			t.Errorf("%s shares ino with %s", e.name, o)
		}
		inos[e.ino] = e.name
	}

	if _, err := exec.LookPath("cpio"); err == nil {
		cmd := exec.Command("cpio", "-it", "--quiet")
		cmd.Stdin = bytes.NewReader(out.Bytes())
		lo, err := cmd.Output()
		if err != nil {
			t.Fatalf("cpio -it: %v", err)
		}
		if s := strings.Join(strings.Fields(string(lo)), " "); s != want {
			t.Errorf("cpio -it: %s", s)
		}
	}
}

func TestCpioHardlinkWithoutTarget(t *testing.T) {
	c := NewCpioWriter(io.Discard)
	err := c.WriteTar(&tar.Header{Name: "b", Typeflag: tar.TypeLink, Linkname: "a"}, nil, 1)
	if err == nil {
		t.Fatal("want error")
	}
}

func TestCpioShortData(t *testing.T) {
	c := NewCpioWriter(io.Discard)
	err := c.WriteTar(&tar.Header{Name: "a", Typeflag: tar.TypeReg, Size: 10}, strings.NewReader("abc"), 1)
	if err == nil || !strings.Contains(err.Error(), "short") {
		t.Fatalf("err %v", err)
	}
}

func TestCpioUncompressed(t *testing.T) {
	var out bytes.Buffer
	c := NewCpioWriter(&out)
	for i := range 3 {
		if err := c.AddFile(fmt.Sprintf("d/f%d", i), 0o644, bytes.Repeat([]byte("x"), i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if es := readCpio(t, out.Bytes()); len(es) != 4 || es[3].data != "xx" {
		t.Fatalf("%+v", es)
	}
}
