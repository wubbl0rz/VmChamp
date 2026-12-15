package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	docker "github.com/fsouza/go-dockerclient"
)

// fakeImages is an engine with images and containers that filters
// /images/json by reference and labels as an engine does and removes
// tags on DELETE.
type fakeImages struct {
	mu         sync.Mutex
	imgs       []docker.APIImages
	containers []docker.APIContainers
	removed    []string
}

func (f *fakeImages) serve(t *testing.T) *docker.Client {
	return engineClient(t, func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/images/json"):
			var filters map[string][]string
			if s := r.URL.Query().Get("filters"); s != "" {
				if err := json.Unmarshal([]byte(s), &filters); err != nil {
					t.Fatal(err)
				}
			}
			out := []docker.APIImages{}
			for _, img := range f.imgs {
				if len(img.RepoTags) > 0 && f.matches(img, filters) {
					out = append(out, img)
				}
			}
			json.NewEncoder(w).Encode(out)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/json"):
			json.NewEncoder(w).Encode(f.containers)
		case r.Method == http.MethodDelete:
			_, name, _ := strings.Cut(r.URL.Path, "/images/")
			name, _ = url.PathUnescape(name)
			f.removed = append(f.removed, name)
			for i := range f.imgs {
				f.imgs[i].RepoTags = slices.DeleteFunc(f.imgs[i].RepoTags, func(t string) bool { return t == name })
			}
			w.Write([]byte("[]"))
		default:
			http.NotFound(w, r)
		}
	})
}

func (f *fakeImages) matches(img docker.APIImages, filters map[string][]string) bool {
	for _, ref := range filters["reference"] {
		if !slices.ContainsFunc(img.RepoTags, func(t string) bool { return strings.HasPrefix(ShortTag(t), ref+":") }) {
			return false
		}
	}
	for _, l := range filters["label"] {
		k, v, hasV := strings.Cut(l, "=")
		got, ok := img.Labels[k]
		if !ok || hasV && got != v {
			return false
		}
	}
	return true
}

// inSetup makes this test's run of setup dir ("": the default one).
func inSetup(t *testing.T, dir string) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("VMCHAMP_DIR", dir)
	t.Setenv(TestRunEnv, "")
}

func baseImg(id, tag, setup string) docker.APIImages {
	l := map[string]string{"vmchamp.base-user": "max:1000", "vmchamp.base-distro": "debian"}
	if setup != "" {
		l[SetupLabel] = setup
	}
	return docker.APIImages{ID: id, RepoTags: []string{"vmchamp-base:" + tag}, Labels: l, Size: 1 << 30}
}

// A base build in setup B removes the older bases of B only: setup A's
// current base and the default setup's (no label) keep their tags.
func TestRemoveBaseTagsOwnSetup(t *testing.T) {
	inSetup(t, "/var/tmp/setup-b")
	b := SetupValue()
	if b == "" {
		t.Fatal("no setup value")
	}
	f := &fakeImages{imgs: []docker.APIImages{
		baseImg("a", "a1", "setup-aaaaaaaaaaaa"),
		baseImg("d", "d1", ""),
		baseImg("b0", "b0", b),
		baseImg("b1", "b1", b),
	}}
	cli := f.serve(t)
	RemoveBaseTags(context.Background(), cli, "vmchamp-base:b1", []string{"vmchamp.base-user=max:1000", "vmchamp.base-distro=debian", "!vmchamp.base-kind"}, io.Discard)
	if got := strings.Join(f.removed, " "); got != "vmchamp-base:b0" {
		t.Errorf("setup B removed %q, want only vmchamp-base:b0", got)
	}

	// The default setup: its own are those without the label.
	inSetup(t, "")
	f.removed = nil
	f.imgs = append(f.imgs, baseImg("d2", "d2", ""))
	RemoveBaseTags(context.Background(), cli, "vmchamp-base:d2", []string{"vmchamp.base-user=max:1000"}, io.Discard)
	if got := strings.Join(f.removed, " "); got != "vmchamp-base:d1" {
		t.Errorf("default setup removed %q, want only vmchamp-base:d1", got)
	}
}

// PruneLayerImages leaves another setup's layers alone, even on a base
// that lost its tag.
func TestPruneLayerImagesOwnSetup(t *testing.T) {
	inSetup(t, "/var/tmp/setup-b")
	layer := func(id, base, setup string) docker.APIImages {
		l := map[string]string{"vmchamp.layer": id, "vmchamp.layer-base": base}
		if setup != "" {
			l[SetupLabel] = setup
		}
		return docker.APIImages{ID: id, RepoTags: []string{"vmchamp-layer:" + id}, Labels: l}
	}
	f := &fakeImages{imgs: []docker.APIImages{
		baseImg("b1", "b1", SetupValue()),
		layer("la", "gone-a", "setup-aaaaaaaaaaaa"),
		layer("lb", "gone-b", SetupValue()),
		layer("lc", "b1", SetupValue()),
	}}
	PruneLayerImages(context.Background(), f.serve(t), io.Discard)
	if got := strings.Join(f.removed, " "); got != "vmchamp-layer:lb" {
		t.Errorf("removed %q, want only vmchamp-layer:lb", got)
	}
}

// OldBases offers only this setup's bases that are neither kept nor
// under a container (directly or by a layer), layers first; the
// default setup's are those without the label.
func TestOldBases(t *testing.T) {
	inSetup(t, "/var/tmp/setup-b")
	b := SetupValue()
	lay := docker.APIImages{ID: "lb", RepoTags: []string{"vmchamp-layer:lb"}, Labels: map[string]string{"vmchamp.layer": "lb", "vmchamp.layer-base": "b0", SetupLabel: b}, Size: 5}
	lay2 := docker.APIImages{ID: "lu", RepoTags: []string{"vmchamp-layer:lu"}, Labels: map[string]string{"vmchamp.layer": "lu", "vmchamp.layer-base": "b4", SetupLabel: b}}
	f := &fakeImages{
		imgs: []docker.APIImages{
			baseImg("a", "a1", "setup-aaaaaaaaaaaa"), // another setup
			baseImg("d", "d1", ""),                   // the default setup
			baseImg("b0", "b0", b),                   // old, unused: goes with its layer
			baseImg("b1", "b1", b),                   // recorded
			baseImg("b2", "b2", b),                   // a machine on it (BaseIDLabel)
			baseImg("b3", "b3", b),                   // a container on it, by tag
			baseImg("b4", "b4", b),                   // a container on its layer
			lay, lay2,
		},
		containers: []docker.APIContainers{{ID: "c1", Image: "vmchamp-base:b3"}, {ID: "c2", Image: "lu"}},
	}
	cli := f.serve(t)
	got, err := OldBases(context.Background(), cli, map[string]bool{"b1": true, "b2": true})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, img := range got {
		ids = append(ids, img.ID+":"+strings.Join(img.Tags, ","))
	}
	if want := []string{"lb:vmchamp-layer:lb", "b0:vmchamp-base:b0"}; !slices.Equal(ids, want) {
		t.Errorf("setup B: %q, want %q", ids, want)
	}

	inSetup(t, "")
	got, err = OldBases(context.Background(), cli, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "d" || got[0].What != "base debian" {
		t.Errorf("default setup: %+v, want only d", got)
	}
}
