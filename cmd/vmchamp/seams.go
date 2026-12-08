package main

import (
	"os"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/upgrade"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// What a command calls of a running netd, of the release and of this
// executable, through variables that are the real functions: the tests
// put fakes in their place (with engine.SwapBackend for the backend) to
// drive the commands and check what they say. Nothing else sets them.
var (
	// netdSwitch is engine.SwitchNetwork (start's and network's switch
	// in place).
	netdSwitch = engine.SwitchNetwork
	// netdState is engine.NetworkState (a timed switch, as netd has it).
	netdState = engine.NetworkState
	// netdRestart is engine.RestartContainerNetd (a container's netd
	// gone: start and the bridge start it again).
	netdRestart = engine.RestartContainerNetd

	// rebuildConnect and rebuildBuild are connectFor and buildBase of
	// self rebuild.
	rebuildConnect = connectFor
	rebuildBuild   = buildBase

	// Self upgrade's release key, asset, this vmchamp's version and
	// executable.
	upgradeKey     = upgrade.Key
	upgradeAsset   = upgrade.AssetName
	upgradeOwn     = version.String
	upgradeDev     = version.Dev
	upgradeNewer   = version.Upgrade
	upgradeExePath = os.Executable
)
