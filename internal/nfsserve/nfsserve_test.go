package nfsserve

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/pkg/sftp"

	nfsc "github.com/willscott/go-nfs-client/nfs"
	"github.com/willscott/go-nfs-client/nfs/rpc"
	"github.com/wubbl0rz/VmChamp/internal/nfs3/file"
)

// sftpPair is an SFTP client talking to an in-process SFTP server of
// this host's file system.
func sftpPair(t *testing.T) *sftp.Client {
	t.Helper()
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	srv, err := sftp.NewServer(struct {
		io.Reader
		io.WriteCloser
	}{sr, sw})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	c, err := sftp.NewClientPipe(cr, cw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sw.Close(); cw.Close(); c.Close() })
	return c
}

// tree is a served dir with a file and links in and out of it.
func tree(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(d, "hello"), []byte("hi\n"), 0o644))
	must(os.Mkdir(filepath.Join(d, "sub"), 0o755))
	must(os.Symlink("hello", filepath.Join(d, "rel-in")))
	must(os.Symlink(filepath.Join(d, "hello"), filepath.Join(d, "sub", "abs-in")))
	must(os.Symlink("/etc/passwd", filepath.Join(d, "abs-out")))
	must(os.Symlink("../../etc/hosts", filepath.Join(d, "sub", "rel-out")))
	return d
}

func newFS(t *testing.T, luid, lgid uint32) (*SFTPFS, string) {
	d := tree(t)
	f, err := NewSFTPFS(sftpPair(t), d, luid, lgid)
	if err != nil {
		t.Fatal(err)
	}
	return f, d
}

func TestContain(t *testing.T) {
	for _, c := range []struct{ p, target, want string }{
		{"/r/a", "b", "b"},
		{"/r/a", "/r/b", "b"},
		{"/r/x/a", "/r/b", "../b"},
		{"/r/x/a", "/r", ".."},
		{"/r/x/a", "../b", "../b"},
		{"/r/x/a", "./c/../b", "b"},
		{"/r/x/a", "l/../../b", "../b"},
		{"/r/a", "/r/", "."},
		{"/r/a", "/etc/passwd", ""},
		{"/r/a", "../etc", ""},
		{"/r/x/a", "../../r2/b", ""},
		{"/r/a", "/r2/b", ""},
	} {
		got, err := Contain("/r", c.p, c.target)
		if c.want == "" {
			if !errors.Is(err, ErrOutside) {
				t.Errorf("Contain(%s -> %s) = %q, %v; want ErrOutside", c.p, c.target, got, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("Contain(%s -> %s) = %q, %v; want %q", c.p, c.target, got, err, c.want)
		}
	}
}

// A link out of the served dir must not reach the Mac (it would name a
// Mac file there): Readlink refuses it.
func TestReadlinkContains(t *testing.T) {
	f, _ := newFS(t, 4242, 4343)
	for n, want := range map[string]string{"rel-in": "hello", "sub/abs-in": "../hello", "abs-out": "", "sub/rel-out": ""} {
		got, err := f.Readlink(n)
		if want == "" {
			if !errors.Is(err, ErrOutside) {
				t.Errorf("Readlink(%s) = %q, %v; want ErrOutside", n, got, err)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("Readlink(%s) = %q, %v; want %q", n, got, err, want)
		}
	}
}

func TestOwnerMapAndPaths(t *testing.T) {
	f, d := newFS(t, 4242, 4343)
	fi, err := f.Stat("hello")
	if err != nil {
		t.Fatal(err)
	}
	if x := fi.Sys().(*file.FileInfo); x.UID != 4242 || x.GID != 4343 {
		t.Errorf("owner of hello: %d:%d, want the Mac user 4242:4343", x.UID, x.GID)
	}
	if err := f.Rename("hello", "../../hello2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(d, "hello2")); err != nil {
		t.Errorf("a rename with .. left the served dir: %v", err)
	}
}

// rawCall sends one RPC call and returns the reply body.
func rawCall(t *testing.T, addr string, prog, vers, proc uint32, cred rpc.Auth, args []byte) []byte {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	u := func(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
	var m []byte
	for _, v := range []uint32{7, 0, 2, prog, vers, proc, cred.Flavor, uint32(len(cred.Body))} {
		m = append(m, u(v)...)
	}
	m = append(m, cred.Body...)
	for len(m)%4 != 0 {
		m = append(m, 0)
	}
	m = append(m, u(0)...)
	m = append(m, u(0)...)
	m = append(m, args...)
	if _, err := c.Write(append(u(uint32(len(m))|1<<31), m...)); err != nil {
		t.Fatal(err)
	}
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(c, hdr); err != nil {
		t.Fatal(err)
	}
	body := make([]byte, binary.BigEndian.Uint32(hdr)&^(1<<31))
	if _, err := io.ReadFull(c, body); err != nil {
		t.Fatal(err)
	}
	return body
}

func opaque(b []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(b)))
	out = append(out, b...)
	for len(out)%4 != 0 {
		out = append(out, 0)
	}
	return out
}

func authSysCred(uid uint32) rpc.Auth { return rpc.NewAuthUnix("mac", uid, 20).Auth() }

// mountRaw is a MOUNT of path: its status and the root handle.
func mountRaw(t *testing.T, addr, path string, uid uint32) (uint32, []byte) {
	r := rawCall(t, addr, progMount, 3, 1, authSysCred(uid), opaque([]byte(path)))
	if len(r) < 28 || binary.BigEndian.Uint32(r[8:12]) != 0 || binary.BigEndian.Uint32(r[20:24]) != 0 {
		t.Fatalf("MOUNT %s: reply %x", path, r)
	}
	st := binary.BigEndian.Uint32(r[24:28])
	if st != 0 {
		return st, nil
	}
	n := binary.BigEndian.Uint32(r[28:32])
	return st, r[32 : 32+n]
}

func start(t *testing.T, uid uint32) (*Server, string) {
	f, _ := newFS(t, uid, 20)
	s, err := Start(f, uid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, "127.0.0.1:" + strconv.Itoa(s.Port)
}

// The export is a capability: a wrong path is refused, and so is every
// MOUNT after the first (the path shows in every user's mount table).
// A refused MOUNT once panicked go-nfs: the server must live on.
func TestMountOnce(t *testing.T) {
	s, addr := start(t, 501)
	if st, _ := mountRaw(t, addr, "/vmchamp-guess", 501); st != 13 {
		t.Fatalf("wrong path: status %d, want 13 (EACCES)", st)
	}
	if s.Mounted() {
		t.Fatal("Mounted after a refused MOUNT")
	}
	st, fh := mountRaw(t, addr, s.Export, 0) // mount_nfs: uid 0
	if st != 0 || len(fh) == 0 {
		t.Fatalf("our MOUNT: status %d, handle %x", st, fh)
	}
	if !s.Mounted() {
		t.Fatal("not Mounted after our MOUNT")
	}
	for _, uid := range []uint32{0, 501, 777} {
		if st, _ := mountRaw(t, addr, s.Export, uid); st != 13 {
			t.Fatalf("second MOUNT as uid %d: status %d, want 13", uid, st)
		}
	}
}

// replyStat is (reply_stat, accept_stat or reject_stat, auth_stat).
func replyStat(r []byte) (uint32, uint32, uint32) {
	rs := binary.BigEndian.Uint32(r[8:12])
	if rs == 0 {
		return 0, binary.BigEndian.Uint32(r[20:24]), 0
	}
	var auth uint32
	if len(r) >= 20 {
		auth = binary.BigEndian.Uint32(r[16:20])
	}
	return rs, binary.BigEndian.Uint32(r[12:16]), auth
}

// NFS calls of another uid, or without AUTH_SYS, get AUTH_ERROR (too
// weak); ours and root's are served.
func TestAuthorizeCalls(t *testing.T) {
	s, addr := start(t, 501)
	_, fh := mountRaw(t, addr, s.Export, 0)
	getattr := func(cred rpc.Auth) (uint32, uint32, uint32) {
		return replyStat(rawCall(t, addr, progNFS, 3, 1, cred, opaque(fh)))
	}
	for _, uid := range []uint32{501, 0} {
		if rs, as, _ := getattr(authSysCred(uid)); rs != 0 || as != 0 {
			t.Errorf("GETATTR as uid %d: reply %d/%d, want accepted", uid, rs, as)
		}
	}
	if rs, rj, au := getattr(authSysCred(777)); rs != 1 || rj != 1 || au != 5 {
		t.Errorf("GETATTR as uid 777: %d/%d/%d, want denied/AUTH_ERROR/too weak (1/1/5)", rs, rj, au)
	}
	if rs, rj, _ := getattr(rpc.AuthNull); rs != 1 || rj != 1 {
		t.Errorf("GETATTR with AUTH_NONE: %d/%d, want denied/AUTH_ERROR", rs, rj)
	}
	if rs, as, _ := replyStat(rawCall(t, addr, progNFS, 3, 0, rpc.AuthNull, nil)); rs != 0 || as != 0 {
		t.Errorf("NULL: %d/%d, want accepted", rs, as)
	}
}

// NFSv4 is not served: its PUTROOTFH would give the root without MOUNT.
func TestNoNFSv4(t *testing.T) {
	_, addr := start(t, 501)
	if rs, as, _ := replyStat(rawCall(t, addr, progNFS, 4, 0, authSysCred(501), nil)); rs != 0 || as != 2 {
		t.Errorf("NFSv4 NULL: %d/%d, want PROG_MISMATCH (0/2)", rs, as)
	}
	if rs, as, _ := replyStat(rawCall(t, addr, progNFS, 4, 1, authSysCred(501), nil)); rs != 0 || as != 2 {
		t.Errorf("NFSv4 COMPOUND: %d/%d, want PROG_MISMATCH (0/2)", rs, as)
	}
}

func TestAuthSysUID(t *testing.T) {
	if u, ok := AuthSysUID(authSysCred(1234).Body); !ok || u != 1234 {
		t.Errorf("AuthSysUID = %d, %v", u, ok)
	}
	for _, b := range [][]byte{nil, {0, 0, 0, 0, 0, 0, 1, 0}, {0, 0, 0, 0, 0, 0, 0, 4, 'a', 'b'}} {
		if _, ok := AuthSysUID(b); ok {
			t.Errorf("AuthSysUID(%x) ok", b)
		}
	}
}

// Through an NFS client: the file reads, the owner is the Mac user, a
// link out of the tree does not read.
func TestClientReads(t *testing.T) {
	s, addr := start(t, uint32(os.Getuid()))
	c, err := rpc.DialTCP("tcp", addr, false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	m := nfsc.Mount{Client: c}
	tg, err := m.Mount(s.Export, authSysCred(uint32(os.Getuid())))
	if err != nil {
		t.Fatal(err)
	}
	f, err := tg.Open("hello")
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(f)
	f.Close()
	if err != nil || string(b) != "hi\n" {
		t.Fatalf("read hello: %q, %v", b, err)
	}
	if fa, err := tg.Getattr("hello"); err != nil || fa.UID != uint32(os.Getuid()) {
		t.Errorf("owner of hello: %+v, %v", fa, err)
	}
	if l, err := tg.Open("abs-out"); err == nil {
		got, err := l.Readlink()
		if err == nil {
			t.Errorf("readlink abs-out = %q: a link out of the tree reached the client", got)
		}
	}
}
