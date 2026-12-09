package tools

// The real install test of the apt and dnf repos (slow; Docker):
//
//	VMCHAMP_REPO_INSTALL=1 DOCKER_HOST=unix:///var/run/docker.sock \
//	  go test -count=1 -v -run TestRepoInstall ./tools/
//
// It builds vmchamp 1.0.0-beta.1 and 1.0.0 (development builds without
// the vm bundle, with the real release key), their packages and two
// sites with tools/repo.sh (a throwaway repo key and release key):
// the first with 1.0.0-beta.1, the second with both. A local HTTP
// server serves the first; in each image the install steps (the
// README's, from tools/repo-site.sh's install_steps with the server's
// URL) run as they are written (sudo is the root shell, apt and dnf
// answer yes): vmchamp 1.0.0-beta.1 is installed, the completions
// are there, self upgrade refuses and names the update command. Then
// the server serves the second site and that command, run as it is
// said, brings 1.0.0. VMCHAMP_REPO_IMAGES names other images (spaces).
// Images it pulled are removed at the end.

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

var installImages = []string{
	"debian:12", "debian:13", "debian:testing", "debian:unstable", "ubuntu:24.04",
	"fedora:latest", "almalinux:9", "almalinux:10",
}

func docker(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	return string(out), err
}

// imageTags: the images here, as repository:tag.
func imageTags(t *testing.T) []string {
	t.Helper()
	out, err := docker(t, "images", "--format", "{{.Repository}}:{{.Tag}}")
	if err != nil {
		t.Fatalf("docker images: %v\n%s", err, out)
	}
	return strings.Fields(out)
}

// buildSite runs repo.sh (the key there already) and moves build/pages
// to dst.
func (b *repoBox) buildSite(t *testing.T, url, dst string) {
	t.Helper()
	b.fetch(t)
	write(t, b.key(), b.secret, 0o600)
	out, err := b.run(t, nil, "--sign", "--url", url)
	if err != nil {
		t.Fatalf("repo.sh: %v\n%s", err, out)
	}
	t.Log(out)
	if err := os.Rename(filepath.Join(b.repo, "build/pages"), dst); err != nil {
		t.Fatal(err)
	}
}

// installSteps is tools/repo-site.sh's install_steps for apt or dnf
// and the site at url: what the README shows, what the install test runs.
func installSteps(t *testing.T, manager, url string) string {
	t.Helper()
	out, err := exec.Command("sh", "-c", `. ./repo-site.sh && install_steps "$1" "$2"`, "sh", manager, url).CombinedOutput()
	if err != nil {
		t.Fatalf("install_steps %s: %v\n%s", manager, err, out)
	}
	return string(out)
}

// The README's apt and dnf blocks are the install steps the install
// test runs, for the site on GitHub Pages.
func TestReadmeInstallSteps(t *testing.T) {
	readme := "../README.md"
	if v := os.Getenv("VMCHAMP_README"); v != "" {
		readme = v
	}
	data, err := os.ReadFile(readme)
	if err != nil {
		t.Fatal(err)
	}
	blocks := strings.Split(string(data), "```")
	for _, manager := range []string{"apt", "dnf"} {
		var found []string
		for i := 1; i < len(blocks); i += 2 {
			if strings.Contains(blocks[i], "sudo "+manager+" install vmchamp") {
				found = append(found, blocks[i])
			}
		}
		if len(found) == 0 {
			t.Skipf("%s has no block with \"sudo %s install vmchamp\" (the install steps are not in this README yet)", readme, manager)
		}
		want := installSteps(t, manager, "https://wubbl0rz.github.io/VmChamp")
		if len(found) > 1 {
			t.Errorf("%s has %d blocks with \"sudo %s install vmchamp\", want one", readme, len(found), manager)
			continue
		}
		got, ok := strings.CutPrefix(found[0], "bash\n")
		if !ok || got != want {
			t.Errorf("%s: the %s block is not tools/repo-site.sh's install_steps (a bash block):\n%s\nwant:\n%s", readme, manager, found[0], want)
		}
	}
}

func TestRepoInstall(t *testing.T) {
	if os.Getenv("VMCHAMP_REPO_INSTALL") == "" {
		t.Skip("VMCHAMP_REPO_INSTALL=1 runs it (Docker, pulls images, a few minutes)")
	}
	if out, err := docker(t, "info", "--format", "{{.ServerVersion}}"); err != nil {
		t.Skipf("no docker: %v %s", err, out)
	}
	b := newRepoBox(t)
	images := installImages
	if v := os.Getenv("VMCHAMP_REPO_IMAGES"); v != "" {
		images = strings.Fields(v)
	}

	// The images pulled here go at the end (a tag added to an image that
	// was here is only untagged).
	before := imageTags(t)
	t.Cleanup(func() {
		for _, img := range images {
			if slices.Contains(before, img) {
				continue
			}
			if _, err := docker(t, "image", "inspect", img); err != nil {
				continue
			}
			if out, err := docker(t, "rmi", img); err != nil {
				t.Logf("docker rmi %s: %v %s", img, err, out)
			}
		}
	})

	b.bins = map[string]string{}
	for _, v := range []string{"1.0.0-beta.1", "1.0.0"} {
		bin := filepath.Join(b.dir, "vmchamp-"+v)
		cmd := exec.Command("go", "build", "-trimpath", "-ldflags", "-X github.com/wubbl0rz/VmChamp/internal/version.release="+v, "-o", bin, "./cmd/vmchamp")
		cmd.Dir = ".."
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build: %v\n%s", err, out)
		}
		b.bins[v] = bin
	}

	// The server: on every address, for the containers.
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	var root atomic.Value
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.FileServer(http.Dir(root.Load().(string))).ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	url := fmt.Sprintf("http://host.docker.internal:%d", ln.Addr().(*net.TCPAddr).Port)

	b.release(t, "1.0.0-beta.1", true, nil, "")
	site1 := filepath.Join(b.dir, "site1")
	b.buildSite(t, url, site1)
	b.release(t, "1.0.0", true, nil, "")
	site2 := filepath.Join(b.dir, "site2")
	b.buildSite(t, url, site2)
	root.Store(site1)
	apt, dnf := installSteps(t, "apt", url), installSteps(t, "dnf", url)
	t.Logf("apt:\n%s\ndnf:\n%s", apt, dnf)

	// phase: 1 installs and checks, 2 runs the update command it was told.
	script := func(steps, phase string) string {
		yes := `echo 'APT::Get::Assume-Yes "true";' >/etc/apt/apt.conf.d/90yes; export DEBIAN_FRONTEND=noninteractive`
		zsh := "/usr/share/zsh/vendor-completions/_vmchamp"
		if strings.Contains(steps, "dnf") {
			yes = "echo assumeyes=True >>/etc/dnf/dnf.conf"
			zsh = "/usr/share/zsh/site-functions/_vmchamp"
		}
		if phase == "2" {
			return "set -e; sudo() { \"$@\"; }; export DEBIAN_FRONTEND=noninteractive; hint=$(sed -n 's/.*: update it with //p' /tmp/refusal); echo \"running: $hint\"; eval \"$hint\"; vmchamp --version"
		}
		return "set -e; sudo() { \"$@\"; }; " + yes + "\n" + steps + `
vmchamp --version
for f in /usr/share/bash-completion/completions/vmchamp /usr/share/fish/vendor_completions.d/vmchamp.fish ` + zsh + `; do
	grep -qF /usr/bin/vmchamp "$f" || { echo "$f does not run /usr/bin/vmchamp"; exit 1; }
	! grep -qF stage- "$f" || { echo "$f names the build path"; exit 1; }
done
grep -q 'complete -F' /usr/share/bash-completion/completions/vmchamp
bash -c '. /usr/share/bash-completion/completions/vmchamp && complete -p vmchamp'
if vmchamp self upgrade >/tmp/refusal 2>&1; then echo 'self upgrade went through'; exit 1; else echo "self upgrade: exit $?"; fi
cat /tmp/refusal
`
	}
	top := t // the containers stay for the upgrade
	t.Run("images", func(t *testing.T) {
		for _, img := range images {
			t.Run(strings.ReplaceAll(img, ":", "-"), func(t *testing.T) {
				t.Parallel()
				if out, err := docker(t, "pull", "-q", img); err != nil {
					t.Fatalf("docker pull %s: %v\n%s", img, err, out)
				}
				name := fmt.Sprintf("vmchamp-repo-test-%d-%s", os.Getpid(), strings.NewReplacer(":", "-", "/", "-", ".", "-").Replace(img))
				if out, err := docker(t, "run", "-d", "--rm", "--name", name, "--add-host", "host.docker.internal:host-gateway", img, "sleep", "1800"); err != nil {
					t.Fatalf("docker run: %v\n%s", err, out)
				}
				top.Cleanup(func() { _, _ = docker(top, "rm", "-f", name) })
				steps, manager := apt, "apt"
				if strings.Contains(img, "fedora") || strings.Contains(img, "alma") {
					steps, manager = dnf, "dnf"
				}
				out, err := docker(t, "exec", name, "sh", "-c", script(steps, "1"))
				t.Logf("%s install:\n%s", img, tail(out, 25))
				if err != nil {
					t.Fatalf("%s: %v", img, err)
				}
				if !strings.Contains(out, "vmchamp 1.0.0-beta.1") {
					t.Errorf("%s: not 1.0.0-beta.1", img)
				}
				want := map[string]string{
					"apt": "/usr/bin/vmchamp is installed by apt (package vmchamp): update it with sudo apt update && sudo apt install vmchamp",
					"dnf": "/usr/bin/vmchamp is installed by dnf (package vmchamp): update it with sudo dnf upgrade --refresh vmchamp",
				}[manager]
				if !strings.Contains(out, want) || !strings.Contains(out, "self upgrade: exit 1") {
					t.Errorf("%s: self upgrade said not %q (exit 1)", img, want)
				}
			})
		}
	})
	if t.Failed() {
		return
	}
	root.Store(site2)
	t.Run("upgrade", func(t *testing.T) {
		for _, img := range images {
			t.Run(strings.ReplaceAll(img, ":", "-"), func(t *testing.T) {
				t.Parallel()
				name := fmt.Sprintf("vmchamp-repo-test-%d-%s", os.Getpid(), strings.NewReplacer(":", "-", "/", "-", ".", "-").Replace(img))
				out, err := docker(t, "exec", name, "sh", "-c", script("", "2"))
				t.Logf("%s upgrade:\n%s", img, tail(out, 12))
				if err != nil {
					t.Fatalf("%s: %v", img, err)
				}
				if !strings.HasSuffix(strings.TrimSpace(out), "vmchamp 1.0.0") {
					t.Errorf("%s: not upgraded to 1.0.0", img)
				}
			})
		}
	})
}

func tail(s string, n int) string {
	l := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(l) > n {
		l = append([]string{"…"}, l[len(l)-n:]...)
	}
	return strings.Join(l, "\n")
}
