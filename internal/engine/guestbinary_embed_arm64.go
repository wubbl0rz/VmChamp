//go:build guestbin && arm64

package engine

import _ "embed"

//go:embed guestbin/vmchamp-linux-arm64.xz
var guestBinARM64 []byte

func init() { guestBinaries["arm64"] = guestBinARM64 }
