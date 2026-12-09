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
// Images it pulled are removed at the end. The AUR package has its own:
// TestAurInstall (aur_install_linux_test.go, the release Dockerfile's ARCH).

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// errNoInstallBlock: the README has no block for the manager (yet).
var errNoInstallBlock = errors.New("no block")

// heredocStart finds a here-document's delimiter (<<'EOF', <<EOF, <<-EOF).
var heredocStart = regexp.MustCompile(`<<-?\s*['"]?([A-Za-z_][A-Za-z0-9_]*)['"]?`)

// stripComments drops the whole-line comments (first non-space char #)
// and blank lines of a bash block, except in a here-document (from the
// line with <<'EOF' to the line EOF: the file's content, kept as it is).
// A comment after a command (cmd # …) is not taken out: that line must
// be as install_steps writes it.
func stripComments(block string) string {
	var out []string
	delim := ""
	for _, l := range strings.Split(strings.TrimSuffix(block, "\n"), "\n") {
		if delim != "" {
			out = append(out, l)
			if l == delim {
				delim = ""
			}
			continue
		}
		if t := strings.TrimSpace(l); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if m := heredocStart.FindStringSubmatch(l); m != nil {
			delim = m[1]
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n") + "\n"
}

// checkReadmeBlock: the README's one bash block with "sudo <manager>
// install vmchamp" is want, its comment and blank lines aside.
func checkReadmeBlock(readme, manager, want string) error {
	blocks := strings.Split(readme, "```")
	var found []string
	for i := 1; i < len(blocks); i += 2 {
		if strings.Contains(blocks[i], "sudo "+manager+" install vmchamp") {
			found = append(found, blocks[i])
		}
	}
	switch {
	case len(found) == 0:
		return errNoInstallBlock
	case len(found) > 1:
		return fmt.Errorf("%d blocks with \"sudo %s install vmchamp\", want one", len(found), manager)
	}
	got, ok := strings.CutPrefix(found[0], "bash\n")
	if !ok || stripComments(got) != want {
		return fmt.Errorf("the %s block is not tools/repo-site.sh's install_steps (a bash block; whole comment lines and blank lines outside the here-document aside):\n%s\nwant:\n%s", manager, found[0], want)
	}
	return nil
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
	for _, manager := range []string{"apt", "dnf"} {
		err := checkReadmeBlock(string(data), manager, installSteps(t, manager, "https://wubbl0rz.github.io/VmChamp"))
		if errors.Is(err, errNoInstallBlock) {
			t.Skipf("%s has no block with \"sudo %s install vmchamp\" (the install steps are not in this README yet)", readme, manager)
		}
		if err != nil {
			t.Errorf("%s: %v", readme, err)
		}
	}
}

// Comment and blank lines in the README's block are taken, outside the
// here-document only; a changed command is not.
func TestReadmeInstallStepsComments(t *testing.T) {
	want := installSteps(t, "apt", "https://wubbl0rz.github.io/VmChamp")
	block := func(steps string) string { return "# vmchamp\n\n```bash\n" + steps + "```\n" }
	lines := strings.SplitAfter(want, "\n")
	at := func(i int, add string) string {
		return strings.Join(lines[:i], "") + add + strings.Join(lines[i:], "")
	}
	eof := slices.Index(lines, "EOF\n")
	if eof < 0 {
		t.Fatalf("no here-document in the apt steps:\n%s", want)
	}
	for name, steps := range map[string]string{
		"as written":            want,
		"comment lines":         "# the key\n" + at(1, "  # indented comment\n"),
		"blank lines":           "\n" + at(2, "\n\t\n"),
		"comment after heredoc": at(eof+1, "# then update\n"),
	} {
		if err := checkReadmeBlock(block(steps), "apt", want); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, steps := range map[string]string{
		"comment in heredoc":    at(eof, "# a comment in the file\n"),
		"blank in heredoc":      at(eof, "\n"),
		"comment after command": strings.Replace(want, "sudo install -d -m 0755 /etc/apt/keyrings\n", "sudo install -d -m 0755 /etc/apt/keyrings # the dir\n", 1),
		"changed command":       strings.Replace(want, "install ca-certificates curl", "install curl", 1),
		"command commented out": strings.Replace(want, "sudo install -d", "# sudo install -d", 1),
	} {
		if err := checkReadmeBlock(block(steps), "apt", want); err == nil || errors.Is(err, errNoInstallBlock) {
			t.Errorf("%s: taken (%v):\n%s", name, err, steps)
		}
	}
	if err := checkReadmeBlock(block(want)+block(want), "apt", want); err == nil {
		t.Error("two blocks taken")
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
