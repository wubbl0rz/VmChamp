//go:build !linux && !darwin

package check

import (
	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// hostItems are Host's items on other hosts: what is known everywhere.
func hostItems(e *Env) []Item {
	return []Item{osItem(), cpusItem(), memItem(runcfg.HostMemory()), viewerItem(engine.LookViewerTool())}
}
