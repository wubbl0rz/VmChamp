package project

import (
	"fmt"
	"os"
	"path/filepath"
)

// DirEnv names the variable that moves all of vmchamp's own files:
// set, ConfigDir is $VMCHAMP_DIR/config, CacheDir $VMCHAMP_DIR/cache and
// DataDir $VMCHAMP_DIR/data, whatever XDG_CONFIG_HOME, XDG_CACHE_HOME
// and XDG_DATA_HOME say (those stay for the other programs). Unset or
// empty, the XDG dirs as before. The runtime dir (sockets, locks, pids:
// XDG_RUNTIME_DIR) is not moved. The children vmchamp starts inherit it
// with the environment.
//
// This file is the only one that reads the XDG variables or asks Go for
// the user's cache or config dir (dirs_test checks): every path of
// vmchamp's files comes from ConfigDir, CacheDir or DataDir.
const DirEnv = "VMCHAMP_DIR"

// Root is $VMCHAMP_DIR, "" if unset; an error if it is not absolute.
func Root() (string, error) {
	d := os.Getenv(DirEnv)
	if d == "" {
		return "", nil
	}
	if !filepath.IsAbs(d) {
		return "", fmt.Errorf("%s=%q is not an absolute path", DirEnv, d)
	}
	return filepath.Clean(d), nil
}

// ConfigDir is vmchamp's config dir: $VMCHAMP_DIR/config, else
// $XDG_CONFIG_HOME/vmchamp, else ~/.config/vmchamp. It holds the config,
// the projects' settings and rules, features and groups.
func ConfigDir() (string, error) {
	return ownDir("config", "XDG_CONFIG_HOME", ".config")
}

// DataDir is vmchamp's data dir: $VMCHAMP_DIR/data, else
// $XDG_DATA_HOME/vmchamp, else ~/.local/share/vmchamp. It holds the
// homes kept on the host and the root key.
func DataDir() (string, error) {
	return ownDir("data", "XDG_DATA_HOME", ".local/share")
}

// CacheDir is vmchamp's cache dir: $VMCHAMP_DIR/cache, else the user's
// cache dir (os.UserCacheDir: $XDG_CACHE_HOME, else ~/.cache on Linux)
// and vmchamp in it. All of vmchamp's cached files are under it: images,
// bases, layers, downloads, the projects' logs and locks.
func CacheDir() (string, error) {
	root, err := Root()
	if err != nil {
		return "", err
	}
	if root != "" {
		return filepath.Join(root, "cache"), nil
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "vmchamp"), nil
}

// ownDir is $VMCHAMP_DIR/sub, else $env/vmchamp, else ~/fallback/vmchamp.
func ownDir(sub, env, fallback string) (string, error) {
	root, err := Root()
	if err != nil {
		return "", err
	}
	if root != "" {
		return filepath.Join(root, sub), nil
	}
	base := os.Getenv(env)
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, fallback)
	}
	return filepath.Join(base, "vmchamp"), nil
}
