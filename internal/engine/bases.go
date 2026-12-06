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

// Base is what vmchamp knows of a base image without asking the engine,
// so that start can create a vm machine from its disk (Disk) without the
// engine at all.
type Base struct {
	ID      string `json:"id"`                // the image's ID in the engine
	Built   string `json:"built"`             // when it was built, RFC 3339
	Owner   string `json:"owner"`             // whose base: user and distro, see SetBase
	Disk    string `json:"disk,omitempty"`    // the vm backend's disk, a dir in VMBasesDir; "" if none yet
	Via     string `json:"via,omitempty"`     // where a vm base was built: ViaHost or ViaBuilder
	Snoozed string `json:"snoozed,omitempty"` // when start was told not to offer a rebuild, RFC 3339
	// From is the distro image it was built from: its digest in its
	// repository ("docker.io/library/debian@sha256:…"), or its image ID
	// if the engine knows no digest; "" if unknown (an older record).
	From string `json:"from,omitempty"`
	// Local: pulling From's tag failed, the base was built from the
	// image the engine had (maybe without the latest updates).
	Local bool `json:"local,omitempty"`
}

// basesFile holds the Bases, by engine and image reference, beside the
// base disks it names (VMBasesDir).
func basesFile() (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "vm", "vmchamp-bases.json"), nil
}

// BaseEngine is the engine the bases cli builds are recorded under, and
// that the machines made of them name (vmchamp.engine): the daemon
// (EngineID), not the socket it is reached by. The same reference built
// by two engines (the host's Docker and Podman, a builder VM) is two
// images with IDs of their own, and a machine of one is not outdated by
// the other's build; one daemon behind two sockets ($DOCKER_HOST, a
// docker context) is one engine.
func BaseEngine(cli *docker.Client) (string, error) { return EngineID(cli) }

// engineIDs are the EngineIDs asked for, by client: a run asks once.
var engineIDs sync.Map // *docker.Client → string

// EngineID identifies the daemon cli talks to: "docker:<ID>", the ID
// Docker keeps in its data root (/var/lib/docker/engine-id: the host's,
// a builder VM's on its data disk); for Podman, whose /info makes up a
// new ID at every call, "podman:<host name>:<graph root>", its image
// store.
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

// engineIdentity is EngineID of an engine that says info of itself. A
// Docker without an ID (none known) is told by its host and data root
// as Podman is.
func engineIdentity(info *docker.DockerInfo, podman bool) string {
	switch {
	case podman:
		return "podman:" + info.Name + ":" + info.DockerRootDir
	case info.ID != "":
		return "docker:" + info.ID
	}
	return "docker:" + info.Name + ":" + info.DockerRootDir
}

// engineKey tells a key of the bases file of this vmchamp (EngineID) from
// one of an older vmchamp (an endpoint), whose records Bases drops.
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
		// A broken record (or one of an older vmchamp) only costs a
		// stream or a disk: start over.
		return map[string]map[string]Base{}, nil
	}
	// Those of an older vmchamp too: no machine names their engine. The
	// disks machines were made of stay all the same (PruneVMBases).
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

// BasesOf returns the records of ref by engine: what start knows of it
// before it connects to an engine (it may need none).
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

// NewestBase returns the most recently built record of ref of any
// engine, and that engine: a new machine may come from its disk without
// an engine, and a rebuild on one engine is not undercut
// by an older copy of another's.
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

// SetBase records b as ref built by engine. With replace, it drops the
// engine's records of the other references of b.Owner: a new base of the
// same user and distro replaces those there (the build removes their tags
// in that engine, not in others), and their disks can go
// (PruneVMBases). Runs on different engines (Lock) may record at once:
// the read and write go under a lock of their own.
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
	// Whole or not at all: start may read it beside another vmchamp.
	return fsutil.WriteFile(path, append(data, '\n'), 0o644)
}
