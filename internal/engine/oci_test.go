package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

func layer(t *testing.T, es []tarEntry) v1.Layer {
	t.Helper()
	b := makeTar(t, es)
	l, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil })
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func testImage(t *testing.T) v1.Image {
	t.Helper()
	reg := func(n, data string) tarEntry {
		return tarEntry{h: tar.Header{Name: n, Typeflag: tar.TypeReg, Mode: 0o644}, data: data}
	}
	dir := func(n string) tarEntry { return tarEntry{h: tar.Header{Name: n, Typeflag: tar.TypeDir, Mode: 0o755}} }
	l1 := layer(t, []tarEntry{dir("etc/"), reg("etc/a", "1"), reg("etc/b", "1"), dir("etc/sub/"), reg("etc/sub/c", "1"),
		dir("opt/"), reg("opt/x", "1"), dir("opt/d/"), reg("opt/d/z", "1"), reg("keep", "1"),
		reg("./hard", "h"), {h: tar.Header{Name: "./hardlink", Typeflag: tar.TypeLink, Linkname: "./hard"}}})
	l2 := layer(t, []tarEntry{reg("etc/.wh.a", ""), reg("etc/b", "2"), reg("etc/.wh.sub", ""),
		dir("opt/"), reg("opt/.wh..wh..opq", ""), reg("opt/y", "2")})
	img, err := mutate.AppendLayers(empty.Image, l1, l2)
	if err != nil {
		t.Fatal(err)
	}
	cf, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	cf = cf.DeepCopy()
	cf.OS, cf.Architecture = "linux", runtime.GOARCH
	cf.Config.Env = []string{"PATH=/usr/bin", "LANG=C"}
	img, err = mutate.ConfigFile(img, cf)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func flatContents(t *testing.T, img v1.Image) map[string]string {
	t.Helper()
	rc := Flatten(img)
	defer rc.Close()
	tr := tar.NewReader(rc)
	got := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		if h.Typeflag == tar.TypeLink {
			b = []byte("->" + h.Linkname)
		}
		got[strings.TrimSuffix(h.Name, "/")] = string(b)
	}
	return got
}

func TestFlattenWhiteouts(t *testing.T) {
	got := flatContents(t, testImage(t))
	want := map[string]string{"etc": "", "etc/b": "2", "opt": "", "opt/y": "2", "keep": "1", "hard": "h", "hardlink": "->hard"}
	if !reflect.DeepEqual(got, want) {
		var ks []string
		for k := range got {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		t.Errorf("got %v (%v), want %v", got, ks, want)
	}
}

func TestPullImage(t *testing.T) {
	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	img := testImage(t)

	// Push an index with this platform's image and a decoy.
	other := runtime.GOARCH + "-other"
	decoy, err := mutate.ConfigFile(empty.Image, &v1.ConfigFile{OS: "linux", Architecture: other})
	if err != nil {
		t.Fatal(err)
	}
	idx := mutate.AppendManifests(empty.Index,
		mutate.IndexAddendum{Add: decoy, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: other}}},
		mutate.IndexAddendum{Add: img, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: runtime.GOARCH}}},
	)
	tag, err := name.NewTag(host + "/debian:trixie-slim")
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.WriteIndex(tag, idx); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	dgst, err := idx.Digest()
	if err != nil {
		t.Fatal(err)
	}

	for _, ref := range []string{tag.String(), host + "/debian@" + dgst.String()} {
		dir := t.TempDir()
		pulled, err := PullImage(ctx, ref, dir)
		if err != nil {
			t.Fatal(err)
		}
		cf, err := pulled.ConfigFile()
		if err != nil {
			t.Fatal(err)
		}
		if env := cf.Config.Env; !reflect.DeepEqual(env, []string{"PATH=/usr/bin", "LANG=C"}) {
			t.Errorf("%s: env %v", ref, env)
		}
		if got := flatContents(t, pulled); got["etc/b"] != "2" || len(got) != 7 {
			t.Errorf("%s: %v", ref, got)
		}
		if ents, _ := os.ReadDir(dir); len(ents) != 2 {
			t.Errorf("%s: %d files in the layer dir, want the 2 layers", ref, len(ents))
		}
	}
}

// blobSwap makes pushTestImage's registry serve blob for the blob of
// digest ("": none).
type blobSwap struct {
	digest string
	blob   []byte
}

// pushTestImage pushes testImage to a registry that serves swap's blob
// as set when it is asked, and returns the image's reference and its top
// layer's digest.
func pushTestImage(t *testing.T, swap *blobSwap) (ref string, top v1.Hash) {
	t.Helper()
	reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if swap.digest != "" && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/blobs/"+swap.digest) {
			w.Header().Set("Docker-Content-Digest", swap.digest)
			w.Write(swap.blob)
			return
		}
		reg.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	img := testImage(t)
	tag, err := name.NewTag(strings.TrimPrefix(srv.URL, "http://") + "/debian:trixie-slim")
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(tag, img); err != nil {
		t.Fatal(err)
	}
	ls, err := img.Layers()
	if err != nil {
		t.Fatal(err)
	}
	top, err = ls[len(ls)-1].Digest()
	if err != nil {
		t.Fatal(err)
	}
	return tag.String(), top
}

// A registry (or a man in the middle) that serves another blob for a
// layer: the pull fails and leaves no layer file.
func TestPullImageTamperedLayer(t *testing.T) {
	var swap blobSwap
	ref, top := pushTestImage(t, &swap)
	// The same size as the real blob, one byte off.
	ls, _ := testImage(t).Layers()
	rc, err := ls[len(ls)-1].Compressed()
	if err != nil {
		t.Fatal(err)
	}
	evil, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	evil[len(evil)/2] ^= 1
	swap = blobSwap{top.String(), evil}
	dir := t.TempDir()
	if _, err := PullImage(context.Background(), ref, dir); err == nil {
		t.Fatal("pulled a tampered layer")
	} else if !strings.Contains(err.Error(), top.String()) {
		t.Errorf("error %q does not name the layer", err)
	}
	// The layer below, fetched first, may be there; nothing of the top.
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if b, _ := os.ReadFile(filepath.Join(dir, e.Name())); e.Name() == top.Hex+".layer" || bytes.Equal(b, evil) {
			t.Errorf("left %s", e.Name())
		}
	}
}

// digestLayer is a layer that claims another digest than its blob's.
type digestLayer struct {
	v1.Layer
	digest v1.Hash
}

func (l digestLayer) Digest() (v1.Hash, error) { return l.digest, nil }

// fetchLayer checks the blob it read whole, whatever the layer's reader
// itself checks or not.
func TestFetchLayerChecksDigest(t *testing.T) {
	l := layer(t, []tarEntry{{h: tar.Header{Name: "a", Typeflag: tar.TypeReg, Mode: 0o644}, data: "1"}})
	dir := t.TempDir()
	if p, err := fetchLayer(l, dir); err != nil {
		t.Fatal(err)
	} else if d, _ := l.Digest(); filepath.Base(p) != d.Hex+".layer" {
		t.Errorf("path %s", p)
	}
	other := v1.Hash{Algorithm: "sha256", Hex: strings.Repeat("ab", 32)}
	if _, err := fetchLayer(digestLayer{l, other}, dir); err == nil || !strings.Contains(err.Error(), "the download has sha256:") {
		t.Errorf("wrong digest: %v", err)
	}
	if _, err := fetchLayer(digestLayer{l, v1.Hash{Algorithm: "sha512", Hex: strings.Repeat("ab", 64)}}, dir); err == nil {
		t.Error("took a sha512 digest")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("%d files, want the one good layer", len(ents))
	}
}

// diffIDLayer is a layer with another diff ID than its content's.
type diffIDLayer struct {
	v1.Layer
	diffID v1.Hash
}

func (l diffIDLayer) DiffID() (v1.Hash, error) { return l.diffID, nil }

// Flatten reads every layer to its end and checks its diff ID: a layer
// whose content is not what the config names fails, also when the
// difference is past the tar's end marker, which the tar reader stops at.
func TestFlattenChecksDiffID(t *testing.T) {
	good := makeTar(t, []tarEntry{{h: tar.Header{Name: "a", Typeflag: tar.TypeReg, Mode: 0o644}, data: "1"}})
	goodID, _, err := v1.SHA256(bytes.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	trailing := append(slices.Clone(good), bytes.Repeat([]byte("x"), 4096)...)
	evil := makeTar(t, []tarEntry{{h: tar.Header{Name: "a", Typeflag: tar.TypeReg, Mode: 0o644}, data: "2"}})
	for name, content := range map[string][]byte{"good": good, "trailing": trailing, "other": evil} {
		l, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(content)), nil })
		if err != nil {
			t.Fatal(err)
		}
		img, err := mutate.AppendLayers(empty.Image, diffIDLayer{l, goodID})
		if err != nil {
			t.Fatal(err)
		}
		rc := Flatten(img)
		_, err = io.Copy(io.Discard, rc)
		rc.Close()
		if ok := err == nil; ok != (name == "good") {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil && !strings.Contains(err.Error(), goodID.String()) {
			t.Errorf("%s: error %q does not name the layer", name, err)
		}
	}
}
