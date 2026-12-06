package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// EmptyDir removes everything in dir, a home on the host, through a
// container of the host's engine, as its root; dir itself stays. It is
// for what the user cannot remove: a container machine mounts its home
// from the host, and what root or rootless Podman makes there belongs to
// other users of the host. On a rootful engine root's files are root's,
// rootless Podman's (its storage in ~/.local/share/containers) those of
// the machine user's subordinate ids, 100000 and up, which are no one's
// on the host. On a rootless Podman engine the machine's ids other than
// the user's are the user's subordinate ones of the host, which its
// containers' root has rights over too. A vm machine's home is a share
// of virtiofsd, which runs as the user: its files are all the user's.
//
// The container runs a base image of vmchamp's (any: find is in all of
// them), with no network, and is removed again.
func EmptyDir(ctx context.Context, dir string) error {
	cli, err := dockerClient(ctx)
	if err != nil {
		return err
	}
	k, err := kindOf(cli)
	if err != nil {
		return err
	}
	imgs, err := cli.ListImages(docker.ListImagesOptions{Filters: map[string][]string{"reference": {plan.BaseRepo}}, Context: ctx})
	if err != nil {
		return fmt.Errorf("listing the base images: %w", err)
	}
	image := ""
	for _, img := range imgs {
		for _, tag := range img.RepoTags {
			if strings.HasPrefix(tag, plan.BaseRepo+":") || strings.Contains(tag, "/"+plan.BaseRepo+":") {
				image = img.ID
			}
		}
	}
	if image == "" {
		return errors.New("the engine has no vmchamp base image to run it in")
	}
	const at = "/h"
	host := &docker.HostConfig{NetworkMode: "none", Binds: []string{dir + ":" + at}}
	if k.selinux {
		host.SecurityOpt = []string{selinuxOpt}
	}
	c, err := cli.CreateContainer(docker.CreateContainerOptions{
		Context: ctx,
		Config: &docker.Config{Image: image, User: "root", NetworkDisabled: true,
			Entrypoint: []string{"find", at, "-mindepth", "1", "-delete"}},
		HostConfig: host,
	})
	if err != nil {
		return fmt.Errorf("making the container: %w", err)
	}
	defer cli.RemoveContainer(docker.RemoveContainerOptions{ID: c.ID, Force: true, Context: context.WithoutCancel(ctx)})
	if err := cli.StartContainerWithContext(c.ID, nil, ctx); err != nil {
		return fmt.Errorf("starting the container: %w", err)
	}
	code, err := cli.WaitContainerWithContext(c.ID, ctx)
	if err != nil {
		return fmt.Errorf("waiting for the container: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("find -delete exited %d%s", code, lastLog(ctx, cli, c.ID))
	}
	return nil
}
