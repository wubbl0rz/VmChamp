package main

import (
	"os"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/upgrade"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// Test seams: real functions behind variables so tests can swap in fakes
// (with engine.SwapBackend for the backend). Nothing else sets them.
var (
	// netdSwitch switches a running machine's network in place.
	netdSwitch = engine.SwitchNetwork
	// netdState reads the mode in force from netd.
	netdState = engine.NetworkState
	// netdUntilStop switches a running machine's netd alone, until it stops.
	netdUntilStop = engine.SwitchNetworkUntilStop
	// netdRestart restarts a machine's netd that is gone.
	netdRestart = engine.RestartNetd
	// netdEnd is what it said as it ended.
	netdEnd = engine.NetdEnd

	// self rebuild
	rebuildConnect = connectFor
	rebuildBuild   = buildBase

	// self upgrade
	upgradeKey     = upgrade.Key
	upgradeAsset   = upgrade.AssetName
	upgradeOwn     = version.String
	upgradeDev     = version.Dev
	upgradeNewer   = version.Upgrade
	upgradeExePath = os.Executable
	upgradeOwner   = upgrade.PackageOwner
)
