package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"

	docker "github.com/fsouza/go-dockerclient"
)

// Base is the record of a base image, so start can create a vm machine from
// its Disk without the engine.
type Base struct {
	ID      string `json:"id"`                // the image's ID in the engine
	Built   string `json:"built"`             // when it was built, RFC 3339
	Owner   string `json:"owner"`             // whose base: user and distro, see SetBase
	Disk    string `json:"disk,omitempty"`    // the vm backend's disk, a dir in VMBasesDir; "" if none yet
	Via     string `json:"via,omitempty"`     // where a vm base was built: ViaHost or ViaBuilder
	Snoozed string `json:"snoozed,omitempty"` // when start was told not to offer a rebuild, RFC 3339
	// From is the distro image it was built from: repo digest, else image ID.
	From string `json:"from,omitempty"`
	// Local: pulling From failed; built from the engine's (maybe stale) copy.
	Local bool `json:"local,omitempty"`
}

// basesFile holds the Bases, beside the disks it names (VMBasesDir).
func basesFile() (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "vm", "vmchamp-bases.json"), nil
}

// BaseEngine is the key bases built by cli are recorded under: the daemon
// (EngineID), not its socket, so one daemon behind two sockets is one engine
// and two engines' builds of one ref don't outdate each other's machines.
func BaseEngine(cli *docker.Client) (string, error) { return EngineID(cli) }

// engineIDs are the EngineIDs asked for, by client: a run asks once.
var engineIDs sync.Map // *docker.Client → string

// EngineID identifies the daemon cli talks to: "docker:<engine-id>", or
// "podman:<host>:<graph root>" since Podman's /info makes up a new ID per call.
func EngineID(cli *docker.Client) (string, error) {
	if id, ok := engineIDs.Load(cli); ok {
		return id.(string), nil
	}
	info, err := cli.Info()
	if err != nil {
		return "", fmt.Errorf("asking the engine about itself: %w", err)
	}
	podman := false
	if v, err := cli.Version(); err == nil {
		podman = isPodman(*v)
	}
	id := engineIdentity(info, podman)
	engineIDs.Store(cli, id)
	return id, nil
}

// engineIdentity is EngineID from info; a Docker without an ID is keyed like Podman.
func engineIdentity(info *docker.DockerInfo, podman bool) string {
	switch {
	case podman:
		return "podman:" + info.Name + ":" + info.DockerRootDir
	case info.ID != "":
		return "docker:" + info.ID
	}
	return "docker:" + info.Name + ":" + info.DockerRootDir
}

// engineKey tells an EngineID key from an older endpoint key, which Bases drops.
func engineKey(k string) bool {
	return strings.HasPrefix(k, "docker:") || strings.HasPrefix(k, "podman:")
}

// Bases returns the recorded bases by engine (BaseEngine) and image
// reference; none if there is no record.
func Bases() (map[string]map[string]Base, error) {
	path, err := basesFile()
	if err != nil {
		return map[string]map[string]Base{}, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]map[string]Base{}, nil
	}
	if err != nil {
		return nil, err
	}
	bases := map[string]map[string]Base{}
	if err := json.Unmarshal(b, &bases); err != nil {
		// A broken record only costs a rebuild: start over.
		return map[string]map[string]Base{}, nil
	}
	// No machine names those engines; their disks stay until PruneVMBases.
	maps.DeleteFunc(bases, func(k string, _ map[string]Base) bool { return !engineKey(k) })
	return bases, nil
}

// LookupBase returns the base ref recorded for engine, if there is one.
func LookupBase(engine, ref string) (Base, bool) {
	bases, err := Bases()
	if err != nil {
		return Base{}, false
	}
	b, ok := bases[engine][ref]
	return b, ok
}

// BasesOf returns the records of ref by engine, without asking any engine.
func BasesOf(ref string) map[string]Base {
	bases, _ := Bases()
	of := map[string]Base{}
	for e, refs := range bases {
		if b, ok := refs[ref]; ok {
			of[e] = b
		}
	}
	return of
}

// NewestBase returns the most recently built record of ref on any engine, so
// a rebuild on one engine is not undercut by another's older copy.
func NewestBase(ref string) (engine string, b Base, ok bool) {
	var newest time.Time
	of := BasesOf(ref)
	for _, e := range slices.Sorted(maps.Keys(of)) {
		t, _ := time.Parse(time.RFC3339, of[e].Built)
		if !ok || t.After(newest) {
			engine, b, ok, newest = e, of[e], true, t
		}
	}
	return engine, b, ok
}

// SetBase records b as ref built by engine. replace drops that engine's other
// refs of b.Owner (the build untagged them there), so PruneVMBases can free
// their disks. Locked: runs on different engines may record at once.
func SetBase(engine, ref string, b Base, replace bool) error {
	path, err := basesFile()
	if err != nil {
		return err
	}
	dir, err := lockDir()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	unlock, err := LockFile(ctx, filepath.Join(dir, "bases.lock"), nil)
	if err != nil {
		return fmt.Errorf("recording the base: %w", err)
	}
	defer unlock()
	bases, err := Bases()
	if err != nil {
		return err
	}
	refs := bases[engine]
	if refs == nil {
		refs = map[string]Base{}
		bases[engine] = refs
	}
	if replace {
		for r, o := range refs {
			if r != ref && o.Owner == b.Owner {
				delete(refs, r)
			}
		}
	}
	refs[ref] = b
	data, err := json.MarshalIndent(bases, "", "  ")
	if err != nil {
		return err
	}
	// Atomic: another vmchamp may be reading it.
	return fsutil.WriteFile(path, append(data, '\n'), 0o644)
}
