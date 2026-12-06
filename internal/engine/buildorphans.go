package engine

// The build container of a Build carries BuildLabel: which vmchamp run
// made it. A run killed (SIGKILL, a crash, the host's session gone)
// leaves it behind, sleeping; vmchamp self repair finds those of this
// user on this host whose run is gone (OrphanBuilds) and removes them.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	docker "github.com/fsouza/go-dockerclient"
	"github.com/openshift/imagebuilder"
	"github.com/openshift/imagebuilder/dockerclient"
	"github.com/openshift/imagebuilder/dockerfile/parser"
)

// BuildLabel is on a build container: "<host>/<uid>/<pid>" of the
// vmchamp run that made it (buildOwner). Images have it empty (Build).
const BuildLabel = "vmchamp.build"

// buildCmd is what a build container runs between the steps: it sleeps
// (as imagebuilder's own, "# (imagebuilder)"), named so ps tells it.
var buildCmd = []string{"# (vmchamp build)\n/bin/sleep 86400"}

// buildOwner is BuildLabel's value for this run.
func buildOwner() string {
	host, _ := os.Hostname()
	return host + "/" + strconv.Itoa(os.Getuid()) + "/" + strconv.Itoa(os.Getpid())
}

// parseBuildOwner splits a BuildLabel value; ok false for anything else
// (empty: an image's, or a machine made of one).
func parseBuildOwner(v string) (host string, uid, pid int, ok bool) {
	parts := strings.Split(v, "/")
	if len(parts) != 3 || parts[0] == "" {
		return "", 0, 0, false
	}
	uid, err1 := strconv.Atoi(parts[1])
	pid, err2 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || pid <= 0 || uid < 0 {
		return "", 0, 0, false
	}
	return parts[0], uid, pid, true
}

// buildContainer makes e's build container itself, as imagebuilder's
// Prepare would, but with BuildLabel (and TestRunLabel in a test run):
// it resolves the FROM of node (which it takes out of node, as Prepare
// does) and loads (or pulls) that image. It returns the image for
// Prepare, which then starts the container if a step runs in it.
// Release removes the container.
func buildContainer(ctx context.Context, cli *docker.Client, e *dockerclient.ClientExecutor, b *imagebuilder.Builder, node *parser.Node) (string, error) {
	from, err := b.From(node)
	if err != nil {
		return "", err
	}
	if from == imagebuilder.NoBaseImageSpecifier {
		return "", errors.New("a build FROM scratch is not supported")
	}
	img, err := e.LoadImageWithPlatform(from, b.Platform)
	if err != nil {
		return "", err
	}
	e.Image = img
	shell := []string{"/bin/sh", "-c"}
	if img.Config != nil && len(img.Config.Shell) > 0 {
		shell = img.Config.Shell
	}
	hc := e.HostConfig
	if hc == nil {
		hc = &docker.HostConfig{}
	}
	c, err := cli.CreateContainer(docker.CreateContainerOptions{
		Config: &docker.Config{
			Image: from, Cmd: buildCmd, Entrypoint: shell,
			Labels: labelTestRun(map[string]string{BuildLabel: buildOwner()}),
		},
		HostConfig: hc,
		Context:    ctx,
	})
	if err != nil {
		return "", fmt.Errorf("unable to create build container: %w", err)
	}
	e.Container = c
	id := c.ID
	e.Deferred = append([]func() error{func() error { return removeBuildContainer(cli, id) }}, e.Deferred...)
	return from, nil
}

// removeBuildContainer removes the build container id, stopped first.
func removeBuildContainer(cli *docker.Client, id string) error {
	cli.StopContainer(id, 0)
	err := cli.RemoveContainer(docker.RemoveContainerOptions{ID: id, RemoveVolumes: true, Force: true})
	var gone *docker.NoSuchContainer
	if err != nil && !errors.As(err, &gone) {
		return fmt.Errorf("unable to clean up the build container %s: %w", id, err)
	}
	return nil
}

// OrphanBuild is a build container whose vmchamp run is gone.
type OrphanBuild struct {
	ID      string
	Name    string
	Image   string
	Created time.Time
	PID     int // of the run that made it
}

// processAlive tells whether pid runs (or exists as another user's);
// tests replace it.
var processAlive = func(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// orphanOf tells whether the container of labels is a build container
// of this user on this host (host, uid) whose run is gone: only
// BuildLabel says so, never a machine (DockerLabel), and in a test run
// only one of that run (TestRunLabel). Its run's pid, if so.
func orphanOf(labels map[string]string, host string, uid int) (int, bool) {
	if _, machine := labels[DockerLabel]; machine {
		return 0, false
	}
	if run := os.Getenv(TestRunEnv); run != "" && labels[TestRunLabel] != run {
		return 0, false
	}
	h, u, pid, ok := parseBuildOwner(labels[BuildLabel])
	if !ok || h != host || u != uid || pid == os.Getpid() || processAlive(pid) {
		return 0, false
	}
	return pid, true
}

// OrphanBuilds lists the build containers on cli's engine that a run of
// this user on this host left behind (orphanOf).
func OrphanBuilds(ctx context.Context, cli *docker.Client) ([]OrphanBuild, error) {
	cs, err := cli.ListContainers(docker.ListContainersOptions{All: true, Filters: map[string][]string{"label": {BuildLabel}}, Context: ctx})
	if err != nil {
		return nil, err
	}
	host, _ := os.Hostname()
	var out []OrphanBuild
	for _, c := range cs {
		pid, ok := orphanOf(c.Labels, host, os.Getuid())
		if !ok {
			continue
		}
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		out = append(out, OrphanBuild{ID: c.ID, Name: name, Image: c.Image, Created: time.Unix(c.Created, 0), PID: pid})
	}
	return out, nil
}

// RemoveOrphanBuild removes o, a container OrphanBuilds found.
func RemoveOrphanBuild(cli *docker.Client, o OrphanBuild) error {
	return removeBuildContainer(cli, o.ID)
}
