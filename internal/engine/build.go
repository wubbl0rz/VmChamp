// Package engine builds images and runs machines. Builds go through the
// Docker Engine API (host engine or the builder VM, qbuilder.go) with
// openshift/imagebuilder: plain container/exec/commit calls, no BuildKit.
// A machine is a QEMU VM booting a disk made of the image (vm.go, vmdisk.go)
// or a container of the host's engine (docker.go).
package engine

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"strings"

	docker "github.com/fsouza/go-dockerclient"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/openshift/imagebuilder"
	"github.com/openshift/imagebuilder/dockerclient"
	"github.com/openshift/imagebuilder/dockerfile/parser"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

type BuildOptions struct {
	Dockerfile string // the instructions (not a path)
	Context    string // build context directory
	OutRef     string // e.g. "vmchamp-proj:latest"
	// WorkingDir is set at commit: a WORKDIR makes imagebuilder archive the
	// dir and its parents after every later step.
	WorkingDir string
	// Log gets the raw output; a failed step's error names LogPath.
	Log     io.Writer
	LogPath string
	// Verbose shows the whole output instead of the progress line.
	Verbose bool
	// Spinner shows the progress; nil prints a line per step.
	Spinner *ui.Spinner
	// Out gets the lines shown without a spinner (nil: stdout).
	Out io.Writer
	// Mounts go into the build container only, not the image.
	Mounts []docker.HostMount
	// Prepared, if set, is called once the build container is made.
	Prepared func()
	// Labels, if set, gives labels for the image after the last step.
	Labels func() (map[string]string, error)
}

// Build runs a single-stage Dockerfile in one build container and commits it
// as OutRef. The image OutRef named before stays (see RemoveIfUntagged).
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
	// A RUN step ignores ctx: kill the container on cancel to end it.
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
	// Clear the build container's BuildLabel so the image does not inherit it.
	if b.RunConfig.Labels == nil {
		b.RunConfig.Labels = map[string]string{}
	}
	b.RunConfig.Labels[BuildLabel] = ""
	pr.set("saving the image")
	e.Tag = o.OutRef
	if err := e.Commit(b); err != nil {
		return err
	}
	// Interrupted during the commit: the image may exist, but stop anyway.
	return ctx.Err()
}

// Pull pulls ref even if the engine has it (a build FROM only pulls missing
// images); progress on sp, else a line on out (nil: stdout).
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

// PullEmulated gets ref's image for the GOARCH arch (not the host's) into
// the engine as local, a name of its own (plan.Distro.FromOn): by the
// digest of arch's manifest, so ref's own tag keeps the host's image (an
// engine holds one image per tag, and other builds use it). The image's
// arch is checked.
func PullEmulated(ctx context.Context, cli *docker.Client, ref, arch, local string, sp *ui.Spinner, out io.Writer) error {
	r, err := name.ParseReference(ref)
	if err != nil {
		return err
	}
	if sp != nil {
		sp.Set("pulling " + ref + " for " + arch)
	} else {
		if out == nil {
			out = os.Stdout
		}
		ui.Sub(out, "pulling %s for %s", ref, arch)
	}
	img, err := remote.Image(r, remote.WithContext(ctx), remote.WithAuth(authn.Anonymous),
		remote.WithPlatform(v1.Platform{OS: "linux", Architecture: arch}))
	if err != nil {
		return fmt.Errorf("pull %s for %s: %w", ref, arch, err)
	}
	dg, err := img.Digest()
	if err != nil {
		return fmt.Errorf("pull %s for %s: %w", ref, arch, err)
	}
	repo := r.Context().Name()
	if err := cli.PullImage(docker.PullImageOptions{Repository: repo, Tag: dg.String(), Context: ctx}, docker.AuthConfiguration{}); err != nil {
		return fmt.Errorf("pull %s for %s: %w", ref, arch, err)
	}
	got, err := cli.InspectImage(repo + "@" + dg.String())
	if err != nil {
		return fmt.Errorf("pull %s for %s: %w", ref, arch, err)
	}
	if got.Architecture != arch {
		return fmt.Errorf("pull %s for %s: the engine holds it for %s", ref, arch, got.Architecture)
	}
	lrepo, tag := docker.ParseRepositoryTag(local)
	return cli.TagImage(got.ID, docker.TagImageOptions{Repo: lrepo, Tag: tag, Force: true, Context: ctx})
}

// execute is dockerclient's Execute with a ctx check before each step, so
// Ctrl+C stops a build, and RUN steps reported to pr.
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
