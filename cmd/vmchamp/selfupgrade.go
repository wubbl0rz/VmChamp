package main

// vmchamp self upgrade: the newest release in place of this vmchamp,
// checked with the release key compiled in (internal/upgrade).

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/upgrade"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// selfUpgradeFlags returns the flag set of self upgrade and its --check.
func selfUpgradeFlags() (fl *flag.FlagSet, check *bool) {
	fl = newFlags("self upgrade")
	check = fl.Bool("check", false, "only say whether there is a newer release")
	return fl, check
}

// upgradeClient fetches the release: no overall timeout (the binary is
// large on a slow line), but one for the answer to come.
var upgradeClient = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	TLSHandshakeTimeout:   15 * time.Second,
	ResponseHeaderTimeout: 30 * time.Second,
}}

// selfUpgrade is vmchamp self upgrade: it fetches the latest release's
// SHA256SUMS and its minisign 2 signature (upgrade.BaseURL), checks them
// with the release key compiled in, takes the version from the signed
// comment and, if it is newer than this vmchamp, the binary for this
// OS and architecture, checks its sum and puts it in place of this
// executable atomically. It refuses without a release key, for an
// executable a package manager installed, in a directory it cannot
// write, and for a release not newer (no downgrade). --check only says.
func selfUpgrade(ctx context.Context, args []string) error {
	fl, check := selfUpgradeFlags()
	parseFlags(fl, args)
	if fl.NArg() > 0 {
		commandError(fl.Name(), "unexpected arguments %q", fl.Args())
	}
	pk, err := upgrade.Key()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	path, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	owner := upgrade.PackageOwner(ctx, exe, path)
	if owner != nil && !*check {
		return errors.New(owner.Message(path))
	}
	own := version.String()
	var sp *ui.Spinner
	if ui.Live() {
		sp = ui.NewSpinner(os.Stdout)
		defer sp.Stop()
		sp.Set("looking for a newer vmchamp")
	}
	stop := func() {
		if sp != nil {
			sp.Stop()
		}
	}
	base := upgrade.BaseURL()
	rel, err := upgrade.Fetch(ctx, upgradeClient, base, pk)
	if err != nil {
		return fmt.Errorf("checking the release at %s: %w", base, err)
	}
	newest := rel.Version.String()
	if !version.Upgrade(rel.Version) {
		stop()
		if newest == own {
			fmt.Printf("vmchamp %s is up to date: the newest release\n", own)
			return nil
		}
		return fmt.Errorf("the release at %s is vmchamp %s, older than this %s: no downgrade", base, newest, own)
	}
	asset := upgrade.AssetName()
	sum, ok := rel.Sums[asset]
	if !ok {
		return fmt.Errorf("vmchamp %s has no %s in its %s: none for %s/%s", newest, asset, upgrade.SumsName, runtime.GOOS, runtime.GOARCH)
	}
	this := "this is " + own
	if version.Dev() {
		this = "this is a development build (" + own + "), not a release"
	}
	if *check {
		stop()
		fmt.Printf("vmchamp %s is out, %s\n", newest, this)
		if owner != nil {
			fmt.Println(owner.Message(path))
		} else {
			fmt.Printf("%s installs it\n", ui.Cyan("vmchamp self upgrade"))
		}
		return nil
	}
	if sp != nil {
		sp.Set("downloading vmchamp " + newest)
	}
	err = upgrade.Install(path, asset, sum, func() (io.ReadCloser, error) {
		return upgrade.Open(ctx, upgradeClient, base+"/"+asset)
	})
	var nw *upgrade.NotWritableError
	if errors.As(err, &nw) {
		return fmt.Errorf("%v: run it as the directory's owner (sudo vmchamp self upgrade for a system one)", err)
	}
	if err != nil {
		return err
	}
	stop()
	fmt.Printf("upgraded vmchamp %s → %s%s\n", own, newest, ui.Aside(path))
	fmt.Println(ui.Dim("machines get the new vmchamp at their next start; a start says if one needs a new machine"))
	return nil
}
