// Package engine builds the image and runs the machines. Build talks to
// the host's engine (Docker, Podman, …), or the QEMU builder VM's (see
// qbuilder.go), through the Docker Engine API (no CLI) and runs the
// Dockerfile with openshift/imagebuilder, which executes it with plain
// container/exec/archive/commit calls: no BuildKit, no /build endpoint.
// A machine is a QEMU VM booting the distro's own kernel from a disk made
// of the image (vm.go, vmdisk.go), or a container of the host's engine
// (docker.go).
package engine

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"strings"

	docker "github.com/fsouza/go-dockerclient"
	"github.com/openshift/imagebuilder"
	"github.com/openshift/imagebuilder/dockerclient"
	"github.com/openshift/imagebuilder/dockerfile/parser"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

type BuildOptions struct {
	Dockerfile string // the instructions (not a path)
	Context    string // build context directory
	OutRef     string // e.g. "vmchamp-proj:latest"
	// WorkingDir is set on the committed image instead of a WORKDIR, which
	// makes imagebuilder archive the directory and its parents after every
	// later step. "" keeps what the Dockerfile left.
	WorkingDir string
	// Log gets the whole output, raw, LogPath names it (a path, or the
	// command that shows it) in the error of a failed step. Nil logs
	// nothing.
	Log     io.Writer
	LogPath string
	// Verbose shows the whole output on a terminal too, not the progress
	// line (see progress).
	Verbose bool
	// Spinner is the line the build shows its progress on, the command's
	// (ui.Task.Spinner), whose clock it keeps. Nil: a line per step.
	Spinner *ui.Spinner
	// Out gets the lines shown without a spinner (nil: stdout).
	Out io.Writer
	// Mounts go into the build container (the RUN steps see them; the
	// image does not get them).
	Mounts []docker.HostMount
	// Prepared is called once the build container is made (nil: not).
	Prepared func()
	// Labels, if not nil, gives labels to put on the image after the
	// last step, before the commit (an error fails the build): what the
	// steps found out.
	Labels func() (map[string]string, error)
}

// Build runs the Dockerfile in one build container and commits the result
// as OutRef, showing its progress on stdout (see progress). Only
// single-stage Dockerfiles are supported. The image OutRef named before
// stays: see RemoveIfUntagged.
func Build(ctx context.Context, cli *docker.Client, o BuildOptions) error {
	node, err := imagebuilder.ParseDockerfile(strings.NewReader(o.Dockerfile))
	if err != nil {
		return err
	}
	pr := newProgress(o.Spinner, o.Verbose, o.Log, o.LogPath)
	if o.Out != nil {
		pr.out = o.Out
	}
	stdout, stderr := pr.writer(false), pr.writer(true)

	e := dockerclient.NewClientExecutor(cli)
	e.Directory = o.Context
	e.Excludes = []string{}
	e.AllowPull = true
	// NewClientExecutor leaves AuthFn nil, but pulling calls it -> panic.
	e.AuthFn = dockerclient.NoAuthFn
	e.HostConfig = &docker.HostConfig{Mounts: o.Mounts}
	e.Out, e.ErrOut = stdout, stderr
	e.LogFn = pr.logf
	defer func() {
		for _, err := range e.Release() {
			fmt.Fprintln(os.Stderr, "cleanup:", err)
		}
	}()

	pr.set("preparing the build")
	b := imagebuilder.NewBuilder(nil)
	from, err := buildContainer(ctx, cli, e, b, node)
	if err == nil {
		err = e.Prepare(b, node, from)
	}
	if err != nil {
		if o.Prepared != nil {
			o.Prepared()
		}
		return err
	}
	if o.Prepared != nil {
		o.Prepared()
	}
	// A RUN step does not watch ctx: on Ctrl+C the build container is
	// killed, which ends the step. Release removes it then. Prepare made the
	// container, so this does not race with setting it.
	if e.Container != nil {
		id := e.Container.ID
		defer context.AfterFunc(ctx, func() {
			cli.KillContainer(docker.KillContainerOptions{ID: id, Context: context.Background()})
		})()
	}
	if err := execute(ctx, e, b, node, pr, stdout, stderr); err != nil {
		return err
	}
	if o.WorkingDir != "" {
		b.RunConfig.WorkingDir = o.WorkingDir
	}
	if o.Labels != nil {
		ls, err := o.Labels()
		if err != nil {
			return err
		}
		if b.RunConfig.Labels == nil {
			b.RunConfig.Labels = map[string]string{}
		}
		maps.Copy(b.RunConfig.Labels, ls)
	}
	b.RunConfig.Labels = labelTestRun(b.RunConfig.Labels)
	// The commit would take the build container's BuildLabel over:
	// empty, the image's (and its machines') says no build.
	if b.RunConfig.Labels == nil {
		b.RunConfig.Labels = map[string]string{}
	}
	b.RunConfig.Labels[BuildLabel] = ""
	pr.set("saving the image")
	e.Tag = o.OutRef
	if err := e.Commit(b); err != nil {
		return err
	}
	// Interrupted during the commit: the image may be there, but the
	// caller is to stop.
	return ctx.Err()
}

// Pull pulls ref from its registry, also when the engine has it: a build
// FROM it only pulls a missing image. It shows so on sp, the command's
// line, or without one in a line on out (nil: stdout).
func Pull(ctx context.Context, cli *docker.Client, ref string, sp *ui.Spinner, out io.Writer) error {
	repo, tag := docker.ParseRepositoryTag(ref)
	if tag == "" {
		tag = "latest"
	}
	if sp != nil {
		sp.Set("pulling " + ref)
	} else {
		if out == nil {
			out = os.Stdout
		}
		ui.Sub(out, "pulling %s", ref)
	}
	err := cli.PullImage(docker.PullImageOptions{Repository: repo, Tag: tag, Context: ctx}, docker.AuthConfiguration{})
	if err != nil {
		return fmt.Errorf("pull %s: %w", ref, err)
	}
	return nil
}

// execute is dockerclient's Execute plus a ctx check before each step: main
// catches Ctrl+C with signal.NotifyContext, so without it a build would not
// stop until it is done. It reports each RUN step to pr.
func execute(ctx context.Context, e *dockerclient.ClientExecutor, b *imagebuilder.Builder, node *parser.Node, pr *progress, stdout, stderr *lineWriter) error {
	for i, child := range node.Children {
		if err := ctx.Err(); err != nil {
			return err
		}
		step := b.Step()
		if err := step.Resolve(child); err != nil {
			return err
		}
		pr.logf("%s", step.Original)
		run := child.Value == "run"
		if run {
			pr.start(step.Original)
		}
		noRunsRemaining := !b.RequiresStart(&parser.Node{Children: node.Children[i+1:]})
		err := b.Run(step, e, noRunsRemaining)
		stdout.flush()
		stderr.flush()
		if err != nil {
			if ctx.Err() != nil {
				// Killed by Ctrl+C (see Build), not failed.
				return ctx.Err()
			}
			if run {
				return pr.fail(err)
			}
			return err
		}
	}
	return nil
}
