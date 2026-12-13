//go:build linuxbin

package engine

import _ "embed"

//go:embed linuxbin/vmchamp-linux-amd64.gz
var linuxBinAMD64 []byte

func init() { linuxBin = linuxBinAMD64 }
