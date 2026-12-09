package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// EmptyDir empties dir, a container machine's home on the host, as root in
// a throwaway container (any vmchamp base, no network). Files made there by
// root or by rootless Podman inside the machine belong to root or to
// subordinate ids, which the user cannot remove directly. A vm machine's
// home needs none of this: virtiofsd runs as the user.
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
