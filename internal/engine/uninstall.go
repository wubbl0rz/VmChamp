package engine

// What vmchamp self uninstall removes of an engine: only what this
// setup of vmchamp (its config and cache dirs) made, never by a
// repository or label alone: an engine may be shared with other users
// and with other setups of the same user (VMCHAMP_DIR).

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	docker "github.com/fsouza/go-dockerclient"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// OwnContainer tells whether m, a container machine, is of the setup
// whose projects' settings are in settingsDir (project.SettingsDir):
// its rules file (UpOptions.RulesFile, rulesLabel) lies there. Another
// setup's (another VMCHAMP_DIR, another user) names its own.
func OwnContainer(m *Machine, settingsDir string) bool {
	r := m.Labels[rulesLabel]
	if r == "" || settingsDir == "" {
		return false
	}
	return filepath.Dir(filepath.Clean(r)) == filepath.Clean(settingsDir)
}

// OwnImage is an image of this setup in an engine: a base image its
// bases file records (Bases), or a features' layer built on one.
type OwnImage struct {
	ID   string
	Tags []string // its tags in plan.BaseRepo or plan.LayerRepo, the only ones removed
	Size int64
	What string // "base debian", "features layer"
}

// ownRun tells whether labels are of this test run, if one runs
// (TestRunEnv): a test removes only what it made.
func ownRun(labels map[string]string) bool {
	run := os.Getenv(TestRunEnv)
	return run == "" || labels[TestRunLabel] == run
}

// OwnImages lists the images of this setup on cli's engine: those of
// recorded (the records of that engine, by ref) still there, by the ID
// recorded, and the features' layers on them (plan.LayerBaseLabel);
// each with its tags of vmchamp's repositories only. In a test run
// only the run's own.
func OwnImages(ctx context.Context, cli *docker.Client, recorded map[string]Base) ([]OwnImage, error) {
	ids := map[string]bool{}
	for _, b := range recorded {
		if b.ID != "" {
			ids[b.ID] = true
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var out []OwnImage
	bases, err := cli.ListImages(docker.ListImagesOptions{Filters: map[string][]string{"reference": {plan.BaseRepo}}, Context: ctx})
	if err != nil {
		return nil, err
	}
	for _, img := range bases {
		if !ids[img.ID] || !ownRun(img.Labels) {
			continue
		}
		what := "base"
		if d := img.Labels[plan.BaseDistroLabel]; d != "" {
			what += " " + d
		}
		if img.Labels[plan.BaseKindLabel] == plan.BaseKindVM {
			what += " (vm)"
		}
		out = append(out, OwnImage{ID: img.ID, Tags: repoTags(img.RepoTags, plan.BaseRepo), Size: img.Size, What: what})
	}
	layers, err := cli.ListImages(docker.ListImagesOptions{Filters: map[string][]string{"label": {plan.LayerBaseLabel}}, Context: ctx})
	if err != nil {
		return nil, err
	}
	for _, img := range layers {
		if !ids[img.Labels[plan.LayerBaseLabel]] || !ownRun(img.Labels) {
			continue
		}
		out = append(out, OwnImage{ID: img.ID, Tags: repoTags(img.RepoTags, plan.LayerRepo), Size: img.Size, What: "features layer"})
	}
	return out, nil
}

// repoTags are those of tags in repo.
func repoTags(tags []string, repo string) []string {
	var out []string
	for _, t := range tags {
		if strings.HasPrefix(ShortTag(t), repo+":") {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

// RemoveOwnImage removes img's tags (OwnImages: those of vmchamp's
// repositories); the engine deletes the image with its last tag, unless
// a container uses it. Layers first: they are built on the bases.
func RemoveOwnImage(ctx context.Context, cli *docker.Client, img OwnImage) error {
	for _, t := range img.Tags {
		if err := cli.RemoveImageExtended(t, docker.RemoveImageOptions{Context: ctx}); err != nil && !errors.Is(err, docker.ErrNoSuchImage) {
			return err
		}
	}
	return nil
}

// BootVolumes lists the boot volumes (BootVolumeLabel) of cli's engine
// that no container uses; in a test run only the run's.
func BootVolumes(ctx context.Context, cli *docker.Client) ([]string, error) {
	vs, err := cli.ListVolumes(docker.ListVolumesOptions{Filters: map[string][]string{"label": {BootVolumeLabel + "=true"}, "dangling": {"true"}}, Context: ctx})
	if err != nil {
		return nil, err
	}
	var names []string
	for _, v := range vs {
		if ownRun(v.Labels) {
			names = append(names, v.Name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// TreeUsage is what dir takes on disk, its sparse files by their blocks.
func TreeUsage(dir string) int64 { return treeUsage(dir) }
