//go:build linuxbin

package engine

import _ "embed"

//go:embed linuxbin/vmchamp-linux-arm64.gz
var linuxBinARM64 []byte

func init() { linuxBin = linuxBinARM64 }
