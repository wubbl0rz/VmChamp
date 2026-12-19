// Package nfsserve serves a dir of a machine as NFSv3 on 127.0.0.1, for
// vmchamp mounts open on a Mac: the kernel's NFS client mounts it as the
// user (mount_nfs, no sudo), the files come over SFTP through vmchamp's
// ssh entry (SFTPFS), so the machine never speaks NFS to the Mac's kernel.
//
// Any local user can reach a loopback port, NFSv3 trusts the uid a caller
// claims, and the export path shows in every user's mount table. So the
// export is a capability: a random path, answered with a root handle
// once (for our mount_nfs, before the path is in the mount table); every
// later MOUNT is refused, and file handles are random 128-bit ids that
// never leave the kernel. Authorize also turns away NFS calls of other
// uids (kernel calls carry the caller's real uid) and every flavour but
// AUTH_SYS.
package nfsserve

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"sync"

	billy "github.com/go-git/go-billy/v5"
	"github.com/willscott/go-nfs-client/nfs/rpc"

	"github.com/wubbl0rz/VmChamp/internal/nfs3"
)

// RPC programs and the AUTH_SYS flavour.
const (
	progNFS   = 100003
	progMount = 100005
	authSys   = 1
)

// FS is what a Server serves: a billy file system that can change
// attributes.
type FS interface {
	billy.Filesystem
	billy.Change
}

// Server is one export on 127.0.0.1:Port.
type Server struct {
	Export string // the export path mount_nfs names: /vmchamp-<32 hex>
	Port   int

	l   net.Listener
	srv *nfs3.Server
	h   *handler
}

// Start serves fs to uid (the Mac user) on a random port of 127.0.0.1.
func Start(fs FS, uid uint32) (*Server, error) {
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	h := &handler{fs: fs, export: "/vmchamp-" + hex.EncodeToString(secret)}
	s := &Server{Export: h.export, Port: l.Addr().(*net.TCPAddr).Port, l: l, h: h}
	s.srv = &nfs3.Server{
		Handler:            cachingHandler(h),
		ConcurrentHandlers: 64,
		MaxConns:           8,
		EnabledNFSVersions: []uint32{3},
		Authorize:          func(hd rpc.Header) bool { return Authorize(hd, uid) },
		Context:            context.Background(),
	}
	go s.srv.Serve(l)
	return s, nil
}

// cachingHandler keeps up to 1<<16 file handles but only 256 READDIR
// listings: one per verifier, so a big guest directory that keeps changing
// would else hold 1<<16 full listings.
func cachingHandler(h nfs3.Handler) nfs3.Handler {
	return nfs3.NewCachingHandlerWithVerifierLimit(h, 1<<16, 256)
}

// Mounted tells whether the one MOUNT the export answers was made.
func (s *Server) Mounted() bool {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	return s.h.used
}

// Close stops serving.
func (s *Server) Close() error {
	err := s.srv.Close()
	s.l.Close()
	return err
}

// AuthSysUID is the uid of an AUTH_SYS credential body.
func AuthSysUID(b []byte) (uint32, bool) {
	if len(b) < 8 {
		return 0, false
	}
	n := binary.BigEndian.Uint32(b[4:8]) // machine name length
	if n > 255 {
		return 0, false
	}
	off := 8 + int(n+3)&^3
	if len(b) < off+4 {
		return 0, false
	}
	return binary.BigEndian.Uint32(b[off : off+4]), true
}

// Authorize lets through a NULL call, any MOUNT call with AUTH_SYS
// (mount_nfs's comes as uid 0; the handler checks path and once) and NFS
// calls with AUTH_SYS of uid or root.
func Authorize(h rpc.Header, uid uint32) bool {
	if h.Proc == 0 {
		return true
	}
	if h.Cred.Flavor != authSys {
		return false
	}
	u, ok := AuthSysUID(h.Cred.Body)
	if !ok {
		return false
	}
	switch h.Prog {
	case progMount:
		return true
	case progNFS:
		return u == uid || u == 0
	}
	return false
}

// handler answers the export's MOUNT once.
type handler struct {
	fs     FS
	export string
	mu     sync.Mutex
	used   bool
}

func (h *handler) Mount(_ context.Context, _ net.Conn, req nfs3.MountRequest) (nfs3.MountStatus, billy.Filesystem, []nfs3.AuthFlavor) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.used || string(req.Dirpath) != h.export {
		return nfs3.MountStatusErrAcces, nil, nil
	}
	h.used = true
	return nfs3.MountStatusOk, h.fs, []nfs3.AuthFlavor{nfs3.AuthFlavorUnix}
}

func (h *handler) Change(billy.Filesystem) billy.Change { return h.fs }

// statVFSer is an FS that knows its sizes (SFTPFS).
type statVFSer interface {
	statVFS() (total, free, avail, files, ffree, favail uint64, err error)
}

func (h *handler) FSStat(_ context.Context, _ billy.Filesystem, s *nfs3.FSStat) error {
	v, ok := h.fs.(statVFSer)
	if !ok {
		return nil
	}
	t, f, a, fi, ff, fa, err := v.statVFS()
	if err != nil {
		return nil
	}
	s.TotalSize, s.FreeSize, s.AvailableSize = t, f, a
	s.TotalFiles, s.FreeFiles, s.AvailableFiles = fi, ff, fa
	return nil
}

// The caching handler around handler keeps the handles.
func (h *handler) ToHandle(billy.Filesystem, []string) []byte { return nil }
func (h *handler) FromHandle([]byte) (billy.Filesystem, []string, error) {
	return nil, nil, errors.New("no handles here")
}
func (h *handler) InvalidateHandle(billy.Filesystem, []byte) error { return nil }
func (h *handler) HandleLimit() int                                { return -1 }
