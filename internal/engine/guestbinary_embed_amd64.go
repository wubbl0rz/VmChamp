//go:build guestbin && amd64

package engine

import _ "embed"

//go:embed guestbin/vmchamp-linux-amd64.xz
var guestBinAMD64 []byte

func init() { guestBinaries["amd64"] = guestBinAMD64 }
