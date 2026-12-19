// Package nfs3 is an NFSv3 server (with the MOUNT protocol) over a
// go-billy file system: vmchamp's own copy of github.com/willscott/go-nfs
// v0.1.0 (Apache-2.0, see LICENSE in this directory), for mounts open on
// a Mac, where the kernel's NFS client mounts it from 127.0.0.1.
//
// Changes to go-nfs v0.1.0:
//   - NFSv4 removed (its PUTROOTFH hands out the root without a MOUNT);
//     the in-memory file system and the example left out;
//   - a refused MOUNT gets no root handle (go-nfs panicked there: any
//     local user could stop the server);
//   - Server.Authorize: a check of each call's RPC header (AUTH_SYS);
//   - denied replies: reject_stat 0/1 and a big-endian auth_stat, as
//     RFC 5531 and XDR want (go-nfs sent its internal code, little-endian);
//   - helpers.CachingHandler moved into this package;
//   - Serve waits and retries when Accept runs out of descriptors (it
//     returned, ending the share); Server.MaxConns caps connections;
//   - a call Authorize refuses is skipped, not buffered; FSINFO offers
//     1 MiB reads and writes (rtmax/wtmax were 1 GiB), READ serves at
//     most 1 MiB (was 16) and a request may be 1 MiB + 64 KiB.
package nfs3
