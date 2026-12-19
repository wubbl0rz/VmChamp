// Changed from mount.go of github.com/willscott/go-nfs v0.1.0 (Apache-2.0,
// LICENSE in this directory) for vmchamp; doc.go lists the changes.

package nfs3

import (
	"bytes"
	"context"

	"github.com/willscott/go-nfs-client/nfs/xdr"
)

const (
	mountServiceID = 100005
)

func init() {
	_ = RegisterVersionedMessageHandler(mountServiceID, 3, uint32(MountProcNull), onMountNull)
	_ = RegisterVersionedMessageHandler(mountServiceID, 3, uint32(MountProcMount), onMount)
	_ = RegisterVersionedMessageHandler(mountServiceID, 3, uint32(MountProcUmnt), onUMount)
}

func onMountNull(ctx context.Context, w *response, userHandle Handler) error {
	return w.writeHeader(ResponseCodeSuccess)
}

func onMount(ctx context.Context, w *response, userHandle Handler) error {
	dirpath, err := xdrReadOpaque(w.req.Body)
	if err != nil {
		return err
	}
	mountReq := MountRequest{Header: w.req.Header, Dirpath: dirpath}
	status, handle, flavors := userHandle.Mount(ctx, w.conn, mountReq)

	if err := w.writeHeader(ResponseCodeSuccess); err != nil {
		return err
	}

	writer := bytes.NewBuffer([]byte{})
	if err := xdr.Write(writer, uint32(status)); err != nil {
		return err
	}

	// Only an accepted mount gets a root handle (go-nfs made one for a
	// refused mount too: a nil file system there panicked the server).
	if status == MountStatusOk && handle != nil {
		_ = xdr.Write(writer, userHandle.ToHandle(handle, []string{}))
		_ = xdr.Write(writer, flavors)
	}
	return w.Write(writer.Bytes())
}

func onUMount(ctx context.Context, w *response, userHandle Handler) error {
	_, err := xdrReadOpaque(w.req.Body)
	if err != nil {
		return err
	}

	return w.writeHeader(ResponseCodeSuccess)
}
