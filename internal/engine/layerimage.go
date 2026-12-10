package engine

// The containers' feature layers (plan's features.go): an image on the
// base image, plan.LayerImage(key), built like the base (a build
// container of the engine, its network), with the boot volume mounted so
// that the install runs from this vmchamp's binary (plan.GuestBin).

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// LayerImageOptions are what BuildLayerImage builds.
type LayerImageOptions struct {
	Base   string // the base image's reference
	BaseID string // and its ID
	Prekey string // plan.LayerPrekey
	Script string // plan.LayerScript
	// Labels are more labels of the image (a custom layer's owner).
	Labels map[string]string
	// Title is the build step's (plan.StepMarker): what the line shows
	// while it runs, the task's phase ("" : "features").
	Title string
	// As BuildOptions' (the build's output and progress).
	Context, LogPath string
	Log              io.Writer
	Verbose          bool
	Spinner          *ui.Spinner
	Out              io.Writer
}

// layerScriptFile is where a layer build puts the script, for its run.
const layerScriptFile = "/var/tmp/vmchamp-layer.sh"

// layerDockerfile is the build of a layer of o.
func layerDockerfile(o LayerImageOptions) string {
	b64 := base64.StdEncoding.EncodeToString([]byte(o.Script))
	title := o.Title
	if title == "" {
		title = "features"
	}
	return "FROM " + o.Base + "\n" +
		"RUN echo " + shq.Quote(plan.StepMarker+title) + " && printf '%s' " + shq.Quote(b64) + " | base64 -d > " + layerScriptFile +
		" && { sh " + layerScriptFile + "; r=$?; rm -f " + layerScriptFile + "; exit $r; }\n"
}

// BuildLayerImage builds the layer of o in cli's engine and tags it
// plan.LayerImage of its key (plan.LayerKey of the sources the install
// took), labeled with what start looks for (plan.Layer*Label). It
// returns that reference.
func BuildLayerImage(ctx context.Context, cli *docker.Client, o LayerImageOptions) (string, error) {
	vol, unlock, err := ensureBootVolume(ctx, cli, o.Base)
	if err != nil {
		return "", err
	}
	unlocked := false
	release := func() {
		if !unlocked {
			unlocked = true
			unlock()
		}
	}
	defer release()
	var out bytes.Buffer
	var key string
	tmp := plan.LayerImage(o.Prekey + "-new")
	err = Build(ctx, cli, BuildOptions{
		Dockerfile: layerDockerfile(o), Context: o.Context, OutRef: tmp,
		Log: io.MultiWriter(cmpWriter(o.Log), &out), LogPath: o.LogPath, Verbose: o.Verbose, Spinner: o.Spinner, Out: o.Out,
		Mounts:   []docker.HostMount{bootVolumeMount(vol)},
		Prepared: release,
		Labels: func() (map[string]string, error) {
			info, err := plan.ParseLayerInfo(out.String())
			if err != nil {
				return nil, err
			}
			key = plan.LayerKey(o.Prekey, info.Sources)
			src, _ := json.Marshal(info.Sources)
			l := map[string]string{
				plan.LayerLabel: key, plan.LayerPrekeyLabel: o.Prekey, plan.LayerBaseLabel: o.BaseID,
				plan.LayerSourcesLabel: string(src), plan.LayerTargetLabel: plan.TargetText(info.OSRelease),
			}
			maps.Copy(l, o.Labels)
			return l, nil
		},
	})
	if err != nil {
		if msg, ok := plan.HomeWriteError(out.String()); ok {
			return "", errors.New(msg)
		}
		return "", err
	}
	ref := plan.LayerImage(key)
	repo, tag := docker.ParseRepositoryTag(ref)
	// One of the same key (start --recreate made it anew): its image
	// goes once the tag is the new one's, unless a container is of it.
	old, _ := cli.InspectImage(ref)
	if err := cli.TagImage(tmp, docker.TagImageOptions{Repo: repo, Tag: tag, Force: true, Context: ctx}); err != nil {
		return "", fmt.Errorf("tagging %s: %w", ref, err)
	}
	if err := RemoveImage(ctx, cli, tmp); err != nil {
		ui.Sub(o.Log, "%v", err)
	}
	if old != nil {
		RemoveIfUntagged(ctx, cli, old.ID, cmpWriter(o.Log))
	}
	return ref, nil
}

// LayerImage is a layer image of the engine: its reference, ID, when it
// was made and the labels plan.Layer*Label.
type LayerImage struct {
	Ref, ID string
	Created int64
	Labels  map[string]string
}

// LayerImagesOf are cli's layer images of prekey, the newest first.
func LayerImagesOf(ctx context.Context, cli *docker.Client, prekey string) ([]LayerImage, error) {
	imgs, err := cli.ListImages(docker.ListImagesOptions{Filters: map[string][]string{"label": {plan.LayerPrekeyLabel + "=" + prekey}}, Context: ctx})
	if err != nil {
		return nil, err
	}
	var ls []LayerImage
	for _, img := range imgs {
		key := img.Labels[plan.LayerLabel]
		want := plan.LayerImage(key)
		if key == "" || !slices.ContainsFunc(img.RepoTags, func(t string) bool { return ShortTag(t) == want }) {
			continue
		}
		ls = append(ls, LayerImage{Ref: want, ID: img.ID, Created: img.Created, Labels: img.Labels})
	}
	slices.SortFunc(ls, func(a, b LayerImage) int { return int(b.Created - a.Created) })
	return ls, nil
}

// PruneLayerImages removes the tags of cli's layer images whose base
// image is no tagged base any more (a rebuild replaced it). The engine
// keeps an image a container uses (it only loses its tag, or keeps it);
// a layer of a current base stays, the cache for the next machine.
// Failing is reported to log, not an error.
func PruneLayerImages(ctx context.Context, cli *docker.Client, log io.Writer) {
	bases, err := cli.ListImages(docker.ListImagesOptions{Filters: map[string][]string{"reference": {plan.BaseRepo}}, Context: ctx})
	if err != nil {
		ui.Sub(log, "listing the base images: %v", err)
		return
	}
	current := map[string]bool{}
	for _, b := range bases {
		current[b.ID] = true
	}
	layers, err := cli.ListImages(docker.ListImagesOptions{Filters: map[string][]string{"label": {plan.LayerLabel}}, Context: ctx})
	if err != nil {
		ui.Sub(log, "listing the layer images: %v", err)
		return
	}
	for _, l := range layers {
		if current[l.Labels[plan.LayerBaseLabel]] {
			continue
		}
		for _, t := range l.RepoTags {
			if !strings.HasPrefix(ShortTag(t), plan.LayerRepo+":") {
				continue
			}
			if err := cli.RemoveImageExtended(t, docker.RemoveImageOptions{Context: ctx}); err != nil {
				ui.Sub(log, "kept %s: %v", t, err)
				continue
			}
			ui.Sub(log, "removed %s", t)
		}
	}
}
