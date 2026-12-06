package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Image returns ref, or nil if it does not exist.
func Image(cli *docker.Client, ref string) (*docker.Image, error) {
	img, err := cli.InspectImage(ref)
	if errors.Is(err, docker.ErrNoSuchImage) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", ref, err)
	}
	return img, nil
}

// RepoDigest is img's digest in the repository of ref (a tag, as
// "docker.io/library/debian:stable-slim"): "<ref's repository>@sha256:…",
// what the pull resolved the tag to. "" if the engine knows none (an
// image built locally, not pulled). Engines name the repository
// differently (Docker "debian", Podman "docker.io/library/debian"): any
// spelling of the same one counts.
func RepoDigest(img *docker.Image, ref string) string {
	if img == nil {
		return ""
	}
	repo, _ := docker.ParseRepositoryTag(ref)
	for _, rd := range img.RepoDigests {
		name, dg, ok := strings.Cut(rd, "@")
		if ok && normRepo(name) == normRepo(repo) {
			return repo + "@" + dg
		}
	}
	return ""
}

// normRepo is a Docker Hub repository without the default registry and
// namespace: "docker.io/library/debian" → "debian".
func normRepo(r string) string {
	for _, p := range []string{"docker.io/", "index.docker.io/", "registry-1.docker.io/"} {
		if s, ok := strings.CutPrefix(r, p); ok {
			r = s
			break
		}
	}
	return strings.TrimPrefix(r, "library/")
}

// ImageAge is how an image the engine has is shown when a pull of it
// failed: its digest (else its ID) and when it was made upstream.
func ImageAge(img *docker.Image, ref string) string {
	id := RepoDigest(img, ref)
	if id == "" {
		id = img.ID
	}
	if _, dg, ok := strings.Cut(id, "@"); ok {
		id = dg
	}
	return fmt.Sprintf("%.19s, created %s", id, ui.Ago(img.Created))
}

// RemoveIfUntagged removes image id once a rebuild has moved its tag away.
// Images that still have a tag, or that an engine container uses, are kept:
// the engine refuses those without force. (vm machines do not count:
// they run from a disk of their own.) Failing to remove is reported, not
// an error.
func RemoveIfUntagged(ctx context.Context, cli *docker.Client, id string, log io.Writer) {
	img, err := cli.InspectImage(id)
	if err != nil || len(img.RepoTags) > 0 {
		return
	}
	if err := cli.RemoveImageExtended(id, docker.RemoveImageOptions{Context: ctx}); err != nil {
		ui.Sub(log, "kept previous image %.19s: %v", id, err)
		return
	}
	ui.Sub(log, "removed previous image %.19s", id)
}

// RemoveImage removes ref; a missing image is not an error.
func RemoveImage(ctx context.Context, cli *docker.Client, ref string) error {
	err := cli.RemoveImageExtended(ref, docker.RemoveImageOptions{Context: ctx})
	if err != nil && !errors.Is(err, docker.ErrNoSuchImage) {
		return fmt.Errorf("remove image %s: %w", ref, err)
	}
	return nil
}

// ShortTag is an engine's name of an image as vmchamp writes it: Podman
// lists vmchamp-base:x as "localhost/vmchamp-base:x" (built) or
// "docker.io/library/vmchamp-base:x" (tagged through its Docker API).
func ShortTag(tag string) string {
	for _, p := range []string{"localhost/", "docker.io/library/", "docker.io/"} {
		if s, ok := strings.CutPrefix(tag, p); ok {
			return s
		}
	}
	return tag
}

// RemoveTags removes the tags of repo ("": of any repository) other than
// keep (a full reference; "" keeps none), on images with all of labels
// ("key" or "key=value") and none of the keys of "!key" ones. The engine
// deletes an image along with its last tag, unless an image built on it or
// a container still uses it: then it only loses the tag, and goes once
// those are gone. Failing to remove is reported, not an error.
func RemoveTags(ctx context.Context, cli *docker.Client, repo, keep string, labels []string, log io.Writer) {
	filters := map[string][]string{}
	if repo != "" {
		filters["reference"] = []string{repo}
	}
	var with, without []string
	for _, l := range labels {
		if k, ok := strings.CutPrefix(l, "!"); ok {
			without = append(without, k)
		} else {
			with = append(with, l)
		}
	}
	if len(with) > 0 {
		filters["label"] = with
	}
	imgs, err := cli.ListImages(docker.ListImagesOptions{Filters: filters, Context: ctx})
	if err != nil {
		ui.Sub(log, "listing %s images: %v", repo, err)
		return
	}
	for _, img := range imgs {
		if slices.ContainsFunc(without, func(k string) bool { _, ok := img.Labels[k]; return ok }) {
			continue
		}
		for _, tag := range img.RepoTags {
			short := ShortTag(tag)
			if short == ShortTag(keep) || (repo != "" && !strings.HasPrefix(short, repo+":")) || tag == "<none>:<none>" {
				continue
			}
			if err := cli.RemoveImageExtended(tag, docker.RemoveImageOptions{Context: ctx}); err != nil {
				ui.Sub(log, "kept %s: %v", tag, err)
				continue
			}
			ui.Sub(log, "removed %s", tag)
		}
	}
}

// RemoveVolume removes the engine volume name; a missing one is not an
// error.
func RemoveVolume(ctx context.Context, cli *docker.Client, name string) error {
	err := cli.RemoveVolumeWithOptions(docker.RemoveVolumeOptions{Name: name, Context: ctx})
	if err != nil && !errors.Is(err, docker.ErrNoSuchVolume) {
		return fmt.Errorf("remove volume %s: %w", name, err)
	}
	return nil
}
