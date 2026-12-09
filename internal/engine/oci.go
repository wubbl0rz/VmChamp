package engine

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

// ociPlatform is the image platform the VM runs.
func ociPlatform() v1.Platform {
	return v1.Platform{OS: "linux", Architecture: runtime.GOARCH}
}

// ociOptions pull anonymously: the default keychain would run the
// docker-credential-* helpers ~/.docker/config.json names.
func ociOptions(ctx context.Context) []remote.Option {
	return []remote.Option{
		remote.WithContext(ctx),
		remote.WithAuth(authn.Anonymous),
		remote.WithPlatform(ociPlatform()),
	}
}

// PullImage downloads ref's layers for linux/GOARCH into dir (the caller
// removes it), each sha256-checked against the manifest before use; Flatten
// checks diff IDs again. No cache: its one user, the builder, is made rarely.
func PullImage(ctx context.Context, ref, dir string) (v1.Image, error) {
	r, err := name.ParseReference(ref)
	if err != nil {
		return nil, err
	}
	img, err := remote.Image(r, ociOptions(ctx)...)
	if err != nil {
		return nil, fmt.Errorf("pull %s: %w", ref, err)
	}
	layers, err := img.Layers()
	if err != nil {
		return nil, fmt.Errorf("pull %s: %w", ref, err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	local := make([]v1.Layer, len(layers))
	for i, l := range layers {
		p, err := fetchLayer(l, dir)
		if err != nil {
			return nil, fmt.Errorf("pull %s: %w", ref, err)
		}
		f, err := tarball.LayerFromFile(p)
		if err != nil {
			return nil, err
		}
		local[i] = checkedLayer{f, l}
	}
	return localImage{img, local}, nil
}

// localImage is a pulled image whose layers are checked local files.
type localImage struct {
	v1.Image
	layers []v1.Layer
}

func (i localImage) Layers() ([]v1.Layer, error) { return i.layers, nil }

// checkedLayer reads a checked local file but reports the remote layer's
// digests, so Flatten checks against the config's diff ID.
type checkedLayer struct {
	v1.Layer          // the file
	remote   v1.Layer // as the image names it
}

func (l checkedLayer) Digest() (v1.Hash, error) { return l.remote.Digest() }
func (l checkedLayer) DiffID() (v1.Hash, error) { return l.remote.DiffID() }

// fetchLayer downloads l's blob to <dir>/<hex>.layer if it matches l's
// digest; else it fails and leaves nothing.
func fetchLayer(l v1.Layer, dir string) (string, error) {
	want, err := l.Digest()
	if err != nil {
		return "", err
	}
	if want.Algorithm != "sha256" || len(want.Hex) != 64 {
		return "", fmt.Errorf("layer %s: not a sha256 digest", want)
	}
	rc, err := l.Compressed()
	if err != nil {
		return "", fmt.Errorf("layer %s: %w", want, err)
	}
	defer rc.Close()
	f, err := os.CreateTemp(dir, ".layer-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), rc)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("layer %s: %w", want, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want.Hex {
		return "", fmt.Errorf("layer %s: the download has sha256:%s", want, got)
	}
	p := filepath.Join(dir, want.Hex+".layer")
	return p, os.Rename(f.Name(), p)
}

// Flatten returns the image's merged filesystem as a tar, whiteouts applied:
// mutate.Extract plus opaque dirs, which Extract ignores. Layers are walked
// top down, so a dir may come after its contents.
func Flatten(img v1.Image) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		tw := tar.NewWriter(pw)
		err := flatten(tw, img)
		if err == nil {
			err = tw.Close()
		}
		pw.CloseWithError(err)
	}()
	return pr
}

const (
	whPrefix = ".wh."
	whOpaque = ".wh..wh..opq"
)

func flatten(tw *tar.Writer, img v1.Image) error {
	layers, err := img.Layers()
	if err != nil {
		return err
	}
	seen := map[string]bool{} // name -> hides everything below it
	opaque := map[string]bool{}
	for i := len(layers) - 1; i >= 0; i-- {
		newOpaque, err := flattenLayer(tw, layers[i], seen, opaque)
		if err != nil {
			return err
		}
		for d := range newOpaque {
			opaque[d] = true
		}
	}
	return nil
}

// flattenLayer writes what of l is not hidden yet and checks all of l, past
// the tar's end marker, against its DiffID, wherever the layer came from.
func flattenLayer(tw *tar.Writer, l v1.Layer, seen, opaque map[string]bool) (map[string]bool, error) {
	diffID, err := l.DiffID()
	if err != nil {
		return nil, err
	}
	if diffID.Algorithm != "sha256" {
		return nil, fmt.Errorf("layer %s: not a sha256 diff ID", diffID)
	}
	rc, err := l.Uncompressed()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	h256 := sha256.New()
	in := io.TeeReader(rc, h256)
	newOpaque := map[string]bool{}
	tr := tar.NewReader(in)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return newOpaque, checkRest(in, h256, diffID)
		}
		if err != nil {
			return nil, err
		}
		name := strings.TrimPrefix(path.Clean("/"+h.Name), "/")
		if name == "" {
			continue
		}
		switch h.Typeflag {
		case tar.TypeSymlink:
			// Drop relative symlinks that leave the rootfs, as Extract does.
			if !path.IsAbs(h.Linkname) && strings.HasPrefix(path.Clean(path.Join(path.Dir(name), h.Linkname)), "..") {
				continue
			}
		case tar.TypeLink:
			h.Linkname = strings.TrimPrefix(path.Clean("/"+h.Linkname), "/")
		}
		dir, base := path.Split(name)
		dir = strings.TrimSuffix(dir, "/")
		if base == whOpaque {
			newOpaque[dir] = true
			continue
		}
		tomb := strings.HasPrefix(base, whPrefix)
		if tomb {
			name = path.Join(dir, strings.TrimPrefix(base, whPrefix))
		}
		if _, ok := seen[name]; ok || hidden(name, seen, opaque) {
			continue
		}
		seen[name] = tomb || h.Typeflag != tar.TypeDir
		if tomb {
			continue
		}
		h.Name = name
		if h.Typeflag == tar.TypeDir {
			h.Name += "/"
		}
		h.Format = tar.FormatPAX
		if err := tw.WriteHeader(h); err != nil {
			return nil, err
		}
		if _, err := io.Copy(tw, tr); err != nil {
			return nil, err
		}
	}
}

// checkRest drains in past the tar's end and checks h against want.
func checkRest(in io.Reader, h hash.Hash, want v1.Hash) error {
	if _, err := io.Copy(io.Discard, in); err != nil {
		return fmt.Errorf("layer %s: %w", want, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want.Hex {
		return fmt.Errorf("layer %s: its content has sha256:%s", want, got)
	}
	return nil
}

// hidden: a parent of name was replaced by a non-dir or whited out in a
// higher layer, or made opaque.
func hidden(name string, seen, opaque map[string]bool) bool {
	for d := path.Dir(name); d != "."; d = path.Dir(d) {
		if seen[d] || opaque[d] {
			return true
		}
	}
	return false
}
