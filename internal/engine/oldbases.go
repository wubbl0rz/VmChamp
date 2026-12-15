package engine

import (
	"context"
	"io"
	"slices"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// baseWhat names a base image by its labels: "base debian", "base debian (vm)".
func baseWhat(labels map[string]string) string {
	what := "base"
	if d := labels[plan.BaseDistroLabel]; d != "" {
		what += " " + d
	}
	if labels[plan.BaseKindLabel] == plan.BaseKindVM {
		what += " (vm)"
	}
	return what
}

// RemoveBaseTags is RemoveTags of plan.BaseRepo for this setup's bases
// only (SetupFilter): another setup's current base may match labels too.
func RemoveBaseTags(ctx context.Context, cli *docker.Client, keep string, labels []string, log io.Writer) {
	RemoveTags(ctx, cli, plan.BaseRepo, keep, append(slices.Clone(labels), SetupFilter()), log)
}

// OldBases lists the older base images of this setup (OwnSetup; in a test
// run only the run's) on cli's engine: none of keep (the IDs of its
// recorded bases and of those its machines are on) and none a container
// is on, directly or by a features layer. Each comes after its layers, so
// RemoveOwnImage in that order frees them. Another setup's bases (since
// bases carry SetupLabel) are never in it; unlabelled ones count as the
// default setup's.
func OldBases(ctx context.Context, cli *docker.Client, keep map[string]bool) ([]OwnImage, error) {
	bases, err := cli.ListImages(docker.ListImagesOptions{Filters: map[string][]string{"reference": {plan.BaseRepo}}, Context: ctx})
	if err != nil {
		return nil, err
	}
	layers, err := cli.ListImages(docker.ListImagesOptions{Filters: map[string][]string{"label": {plan.LayerBaseLabel}}, Context: ctx})
	if err != nil {
		return nil, err
	}
	cs, err := cli.ListContainers(docker.ListContainersOptions{All: true, Context: ctx})
	if err != nil {
		return nil, err
	}
	// A container names its image by ID or by a tag (the engine still
	// refuses to remove the last tag of an image in use).
	byTag := map[string]string{}
	for _, img := range slices.Concat(bases, layers) {
		for _, t := range img.RepoTags {
			byTag[ShortTag(t)] = img.ID
		}
	}
	used := map[string]bool{}
	for _, c := range cs {
		used[c.Image] = true
		if id, ok := byTag[ShortTag(c.Image)]; ok {
			used[id] = true
		}
	}
	baseOf := map[string]string{} // layer ID -> its base's ID
	for _, l := range layers {
		baseOf[l.ID] = l.Labels[plan.LayerBaseLabel]
		if used[l.ID] {
			used[l.Labels[plan.LayerBaseLabel]] = true
		}
	}
	var out []OwnImage
	for _, img := range bases {
		tags := repoTags(img.RepoTags, plan.BaseRepo)
		if len(tags) == 0 || keep[img.ID] || used[img.ID] || !OwnSetup(img.Labels) || !ownRun(img.Labels) {
			continue
		}
		for _, l := range layers {
			if baseOf[l.ID] == img.ID {
				if lt := repoTags(l.RepoTags, plan.LayerRepo); len(lt) > 0 {
					out = append(out, OwnImage{ID: l.ID, Tags: lt, Size: l.Size, What: "features layer"})
				}
			}
		}
		out = append(out, OwnImage{ID: img.ID, Tags: tags, Size: img.Size, What: baseWhat(img.Labels)})
	}
	return slices.Clip(out), nil
}
