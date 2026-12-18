package project

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// DirEnv names the variable that moves vmchamp's config, cache and data
// dirs under one root, overriding the XDG variables; the runtime dir is
// not moved. Children inherit it.
//
// Only this file reads the XDG variables or Go's user dirs (dirs_test
// checks): every path comes from ConfigDir, CacheDir or DataDir.
const DirEnv = "VMCHAMP_DIR"

// SetupHash names the setup with the config dir configDir for home: ""
// for the default one (no config dir given, or ~/.config/vmchamp), else
// 12 hex digits of the config dir's hash. Whatever one user's setups
// share (~/.ssh/vmchamp, the runtime dir, a container engine) is kept
// apart by it.
func SetupHash(home, configDir string) string {
	if configDir == "" || filepath.Clean(configDir) == filepath.Join(home, ".config", "vmchamp") {
		return ""
	}
	sum := sha256.Sum256([]byte(filepath.Clean(configDir)))
	return hex.EncodeToString(sum[:6])
}

// SetupID is the SetupHash of this run's setup (ConfigDir).
func SetupID() string {
	cfg, err := ConfigDir()
	if err != nil {
		return "" // main refuses such a VMCHAMP_DIR before anything runs
	}
	home, _ := os.UserHomeDir()
	return SetupHash(home, cfg)
}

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

// CacheDir is vmchamp's cache dir: $VMCHAMP_DIR/cache, else
// $XDG_CACHE_HOME/vmchamp, else CacheHome(~)/vmchamp. It holds images,
// layers, downloads, and the projects' logs and locks.
func CacheDir() (string, error) {
	root, err := Root()
	if err != nil {
		return "", err
	}
	if root != "" {
		return filepath.Join(root, "cache"), nil
	}
	cache, err := userCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "vmchamp"), nil
}

// userCacheDir is os.UserCacheDir, but on macOS too $XDG_CACHE_HOME wins
// (Go's ignores it there), as XDG_CONFIG_HOME and XDG_DATA_HOME do.
func userCacheDir() (string, error) {
	if d := os.Getenv("XDG_CACHE_HOME"); d != "" && runtime.GOOS == "darwin" {
		if !filepath.IsAbs(d) {
			return "", errors.New("path in $XDG_CACHE_HOME is relative")
		}
		return d, nil
	}
	return os.UserCacheDir()
}

// CacheHome is where home's caches go without XDG_CACHE_HOME: Apple's
// place on macOS, ~/.cache else.
func CacheHome(home string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Caches")
	}
	return filepath.Join(home, ".cache")
}

// CacheHash names the cache dir cacheDir for home: "" for the default one
// (CacheHome(home)/vmchamp, by whatever path leads to it), else 12 hex
// digits of its hash. What one user's cache dirs share (the runtime dir) and what
// belongs to one cache dir (the builder vm: its disk and lock are in it)
// is kept apart by it. The config dir is not in it: setups with their own
// config and one cache share the builder.
func CacheHash(home, cacheDir string) string {
	dir := resolved(cacheDir)
	if cacheDir == "" || home != "" && dir == resolved(filepath.Join(CacheHome(home), "vmchamp")) {
		return ""
	}
	sum := sha256.Sum256([]byte(dir))
	return hex.EncodeToString(sum[:6])
}

// CacheID is the CacheHash of this run's cache dir (CacheDir).
func CacheID() string {
	cache, err := CacheDir()
	if err != nil {
		return "" // main refuses such a VMCHAMP_DIR before anything runs
	}
	home, _ := os.UserHomeDir()
	return CacheHash(home, cache)
}

// resolved is dir without symlinks, or cleaned if it (or a parent) is
// not there yet.
func resolved(dir string) string {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		return r
	}
	return filepath.Clean(dir)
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
