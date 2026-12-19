package nfsserve

import (
	"path"
	"strings"
	"testing"
)

// kernelResolve walks rel from dir like the Mac's namei: ".." of the mount
// root leaves the mount (to the covered dir's parent), links are expanded
// with Contain's answer, relative to the dir they are in. An escape comes
// back as "MAC:" and the path above the mount.
func kernelResolve(t *testing.T, root string, links map[string]string, dir, rel string) string {
	// mount position: list of components below root; negative depth = above the mount
	cur := strings.Split(strings.TrimPrefix(strings.TrimPrefix(dir, root), "/"), "/")
	above := 0
	parts := strings.Split(rel, "/")
	for n := 0; n < len(parts); n++ {
		p := parts[n]
		switch {
		case p == "..":
			if len(cur) == 0 {
				above++
			} else {
				cur = cur[:len(cur)-1]
			}
		case above > 0:
			return "MAC:" + strings.Repeat("../", above) + strings.Join(parts[n:], "/")
		default:
			full := path.Join(append([]string{root}, append(cur, p)...)...)
			if tgt, ok := links[full]; ok {
				c, err := Contain(root, full, tgt)
				if err != nil {
					return "REFUSED"
				}
				parts = append(strings.Split(c, "/"), parts[n+1:]...)
				n = -1
				continue
			}
			cur = append(cur, p)
		}
	}
	if above > 0 {
		return "MAC:" + strings.Repeat("../", above)
	}
	return path.Join(append([]string{root}, cur...)...)
}

// A link through another link and then ".." must not leave the mount:
// Contain checks the text, the Mac resolves b before the "..".
func TestContainEscapeViaLinkThenDotDot(t *testing.T) {
	root := "/w"
	d := "/w/d1/d2/d3/d4"
	links := map[string]string{
		d + "/b": "../../../..",                            // -> /w, accepted
		d + "/a": "b/../../../../Users/me/.ssh/id_ed25519", // lexically /w/d1/Users/...
	}
	for l, tg := range links {
		if c, err := Contain(root, l, tg); err != nil {
			t.Fatalf("%s -> %s refused: %v", l, tg, err)
		} else {
			t.Logf("Contain(%s -> %s) = %q", l, tg, c)
		}
	}
	got := kernelResolve(t, root, links, d, "a")
	t.Logf("kernel resolves %s/a to %s", d, got)
	if strings.HasPrefix(got, "MAC:") {
		t.Fatalf("link escapes the mount: %s", got)
	}
}

// Serving the machine's "/" keeps links in it (root+"/" was "//").
func TestContainRootSlash(t *testing.T) {
	for _, c := range []struct{ p, target, want string }{
		{"/a/l", "/etc/passwd", "../etc/passwd"},
		{"/a/l", "../b", "../b"},
		{"/l", "/", "."},
		{"/a/l", "b/../../../c", "../c"},
	} {
		if got, err := Contain("/", c.p, c.target); err != nil || got != c.want {
			t.Errorf("Contain(/, %s -> %s) = %q, %v; want %q", c.p, c.target, got, err, c.want)
		}
	}
}
