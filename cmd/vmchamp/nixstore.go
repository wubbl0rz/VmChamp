package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// The feature nix keeps Nix's store in the machine's home, mounted on /nix
// (the paths of Nix's binary cache are /nix/store's), so that it outlives a
// new machine, as the profile in the home does.
const (
	nixFeature   = "nix"
	nixStoreDir  = ".nix"
	nixStorePath = "/nix"
)

// nixVolume is the volume of the home's Nix store (homeDir/.nix on /nix) when
// features have nix, else "". It makes the dir. The machine writes the home:
// anything there but a dir (a symlink to a host dir of the user's) is
// refused.
func nixVolume(homeDir, features string) (string, error) {
	names, err := settings.ParseFeatures(features)
	if err != nil || !slices.Contains(names, nixFeature) {
		return "", err
	}
	d := filepath.Join(homeDir, nixStoreDir)
	fi, err := os.Lstat(d)
	switch {
	case os.IsNotExist(err):
		if err := os.Mkdir(d, 0o755); err != nil {
			return "", err
		}
	case err != nil:
		return "", err
	case !fi.IsDir():
		return "", fmt.Errorf("%s is not a directory: the feature nix keeps its store there; remove it in the machine or on the host", d)
	}
	return d + ":" + nixStorePath, nil
}
