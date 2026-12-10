//go:build vmlive

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/engine"
)

// engineHost is the DOCKER_HOST of backend.
func engineHost(backend string) string {
	if backend == "podman" {
		return cfg.podmanURL
	}
	return cfg.dockerURL
}

// engineCmd runs the docker CLI against backend's engine.
func engineCmd(backend string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = append(os.Environ(), "DOCKER_HOST="+engineHost(backend), "DOCKER_CONFIG="+filepath.Join(live.root, "dockercfg"))
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

// engineReady tells why backend's engine cannot be used, "" if it can.
// On first use it registers the engine for cleanup and removes what
// earlier runs left in it.
func engineReady(backend string) string {
	if _, err := exec.LookPath("docker"); err != nil {
		return "no docker CLI on PATH"
	}
	if engineHost(backend) == "" {
		return "DOCKER_HOST is not set"
	}
	out, err := engineCmd(backend, 20*time.Second, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		return fmt.Sprintf("the engine at %s does not answer: %s", engineHost(backend), firstLine(out))
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if !live.engines[backend] {
		live.engines[backend] = true
		cleanStaleEngine(backend)
		if freshCache {
			// Images and volumes of an emptied kept cache (runLabel).
			removeRunImages(backend, cfg.cache)
		}
	}
	return ""
}

func listLines(backend string, args ...string) ([]string, error) {
	out, err := engineCmd(backend, time.Minute, args...)
	if err != nil {
		return nil, err
	}
	var ls []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			ls = append(ls, l)
		}
	}
	return ls, nil
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}

// cleanEngine removes what the run made in backend's engine: its
// containers with their anonymous volumes, and images and volumes labeled
// with the run (engine.TestRunLabel). Anything found there before, or of
// another run, has no such label and stays; with a kept cache the label
// names the cache dir instead, so those stay too.
func (s *suite) cleanEngine(backend string) {
	if !s.engines[backend] {
		return
	}
	removeContainersUnder(backend, s.root+"/")
	removeRunImages(backend, s.root)
}

// removeRunImages removes backend's images and volumes labeled with the
// run of root: by tag (an image may have several), untagged ones by ID; a
// few rounds, as removing a layer image leaves its parent.
func removeRunImages(backend, root string) {
	filter := "label=" + engine.TestRunLabel + "=" + root
	for range 4 {
		imgs, _ := listLines(backend, "images", "-a", "--filter", filter, "--format", "{{.ID}} {{.Repository}}:{{.Tag}}")
		if len(imgs) == 0 {
			break
		}
		for _, l := range imgs {
			id, ref, _ := strings.Cut(l, " ")
			if strings.Contains(ref, "<none>") {
				ref = id
			}
			engineCmd(backend, time.Minute, "rmi", ref)
		}
	}
	vols, _ := listLines(backend, "volume", "ls", "--filter", filter, "--format", "{{.Name}}")
	for _, v := range vols {
		engineCmd(backend, time.Minute, "volume", "rm", v)
	}
}

// runLabels are the labels that tie a container to a run by a path in
// its root: a machine's project dir, a box's root (hostparts_test.go).
var runLabels = []string{"vmchamp.project", boxLabel}

// removeContainersUnder removes vmchamp containers and boxes whose
// project dir or root lies under prefix, with their anonymous volumes.
func removeContainersUnder(backend, prefix string) {
	for _, label := range runLabels {
		out, _ := listLines(backend, "ps", "-a", "--filter", "label="+label, "--format", `{{.Names}} {{.Label "`+label+`"}}`)
		for _, l := range out {
			name, dir, _ := strings.Cut(l, " ")
			if strings.HasPrefix(dir+"/", prefix) {
				engineCmd(backend, time.Minute, "rm", "-f", "-v", name)
			}
		}
	}
}

// staleRoot tells whether root is the root of an earlier run in this
// VMCHAMP_LIVE_DIR that is gone (cleanStale removed it).
func staleRoot(root string) bool {
	return strings.HasPrefix(root, filepath.Join(cfg.dir, "vmchamp-live-")) && !isDir(root)
}

// cleanStaleEngine removes containers, images and volumes in backend's
// engine of earlier runs whose root is gone (e.g. killed before cleanup).
func cleanStaleEngine(backend string) {
	for _, label := range runLabels {
		out, _ := listLines(backend, "ps", "-a", "--filter", "label="+label, "--format", `{{.Names}} {{.Label "`+label+`"}}`)
		for _, l := range out {
			name, dir, _ := strings.Cut(l, " ")
			if staleRoot(dir) {
				engineCmd(backend, time.Minute, "rm", "-f", "-v", name)
			}
		}
	}
	has := "label=" + engine.TestRunLabel
	runs, _ := listLines(backend, "volume", "ls", "--filter", has, "--format", `{{.Label "`+engine.TestRunLabel+`"}}`)
	if ids, _ := listLines(backend, "image", "ls", "-a", "-q", "--filter", has); len(ids) > 0 {
		out, _ := listLines(backend, append([]string{"image", "inspect", "--format", `{{index .Config.Labels "` + engine.TestRunLabel + `"}}`}, ids...)...)
		runs = append(runs, out...)
	}
	roots := map[string]bool{}
	for _, root := range runs {
		if staleRoot(root) {
			roots[root] = true
		}
	}
	for root := range roots {
		removeRunImages(backend, root)
	}
}
