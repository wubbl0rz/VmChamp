//go:build vmlive

package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// TestHostFiles: the fixes of the security audit's host files findings,
// live (vm, Debian), with one running machine:
//
//   - HF-1, HF-2: no nested projects (a dir in the running machine's
//     project dir, also one the machine made a symlink to a host dir, and
//     a dir that holds it), no project at /, the home or above it: start
//     refuses before anything, naming the other machine and how to
//     remove it;
//   - NETD-6, HF-2: vmchamp's config reached through a link in the project
//     dir (it resolves outside), or a user feature linked into it: refused
//     in every network mode (this one is internet);
//   - HF-5: a ":" in a project dir: a clear error before a build; the
//     ssh entry of a HOME with a space and "%d" in its path works (the
//     key's path quoted, % doubled);
//   - LV-2: ssh NAME through the user's own ssh config with a "Host *"
//     ForwardAgent yes after vmchamp's Include gets no agent while
//     ssh_agent=false, and the agent with ssh_agent=true;
//   - HF-4: a config dir vmchamp makes is 0700, its config file 0600;
//
// and a cloned machine (HF-3): hooks and core.fsmonitor planted in the
// project's .git do not run in start's push nor in pull's fetch; a
// filter driver in the repo's config stops pull with the key named.
func TestHostFiles(t *testing.T) {
	if !slices.Contains(cfg.backends, "vm") {
		t.Skipf("vm is not in %s", envBackends)
	}
	if err := syscall.Access("/dev/kvm", 6); err != nil { // R_OK|W_OK
		t.Skipf("/dev/kvm: %v", err)
	}
	deadline := time.Now().Add(cfg.distroTO)
	m := newMachine(t, machineOpts{backend: "vm", distro: plan.Debian, role: "hf"})
	st := &stepper{t: t, deadline: deadline}

	st.check("config dir modes (HF-4)", func(t *testing.T) {
		fresh := filepath.Join(live.root, "hf-config")
		out, err := m.runEnv(t, cmdTimeout, []string{"XDG_CONFIG_HOME=" + fresh}, "self", "config", "user", "champ")
		if err != nil {
			t.Fatalf("config user champ: %v\n%s", err, indent(out))
		}
		for path, want := range map[string]os.FileMode{
			filepath.Join(fresh, "vmchamp"):           0o700,
			filepath.Join(fresh, "vmchamp", "config"): 0o600,
		} {
			if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != want {
				t.Errorf("%s: %v, want %v (%v)", path, fi.Mode().Perm(), want, err)
			}
		}
	})

	if !st.step("start", func(t *testing.T) { m.start(t, buildTimeout) }) {
		return
	}

	// refused: vmchamp start (args) fails, before anything, saying want.
	refused := func(t *testing.T, env []string, want string, args ...string) {
		t.Helper()
		out, err := m.runEnv(t, cmdTimeout, env, append([]string{"start"}, args...)...)
		if err == nil || !strings.Contains(out, want) {
			t.Errorf("start %v: %v, want an error with %q:\n%s", args, err, want, indent(out))
		}
		if strings.Contains(out, "building") || strings.Contains(out, "ready in") {
			t.Errorf("start %v went on:\n%s", args, indent(out))
		}
	}
	nested := "nested projects are not allowed: remove that machine (vmchamp rm " + m.name + ")"

	st.check("hooks the machine wrote (HF-3)", func(t *testing.T) {
		m.git(t, "init", "-q")
		if out := m.start(t, startTimeout); strings.Contains(out, ".git has hooks") {
			t.Errorf("start after git init (only samples): warned:\n%s", indent(out))
		}
		m.sh(t, `printf '#!/bin/sh\necho planted\n' > /work/.git/hooks/pre-commit && chmod +x /work/.git/hooks/pre-commit`)
		want := ".git has hooks or settings that git on the host runs, new since the last start: .git/hooks/pre-commit"
		hint := "ls -la " + filepath.Join(m.dir, ".git", "hooks")
		out, _ := m.run(t, cmdTimeout, "status")
		if !strings.Contains(out, want) || !strings.Contains(out, hint) {
			t.Errorf("status does not warn %q:\n%s", want, indent(out))
		}
		if out := m.start(t, startTimeout); !strings.Contains(out, want) || !strings.Contains(out, hint) {
			t.Errorf("start does not warn %q:\n%s", want, indent(out))
		}
		// Said once: the next start and status are quiet.
		if out := m.start(t, startTimeout); strings.Contains(out, ".git has hooks") {
			t.Errorf("start again: warned again:\n%s", indent(out))
		}
		if out, _ := m.run(t, cmdTimeout, "status"); strings.Contains(out, ".git has hooks") {
			t.Errorf("status after it: warned again:\n%s", indent(out))
		}
	})

	st.check("nested projects (HF-1)", func(t *testing.T) {
		inner := filepath.Join(m.dir, "inner")
		if err := os.MkdirAll(inner, 0o755); err != nil {
			t.Fatal(err)
		}
		refused(t, nil, "lies in "+m.dir+", the project directory of the machine "+m.name+": "+nested, inner)
		// The audit's attack: the machine makes a dir of its /work a
		// link to a host dir outside every project; a project there
		// would mount that dir. It lies in m's tree all the same.
		outside := filepath.Join(live.root, "hf-outside")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		m.sh(t, "ln -sfn "+outside+" /work/evil")
		refused(t, nil, "lies in "+m.dir+", the project directory of the machine "+m.name, filepath.Join(m.dir, "evil"))
		// A dir that holds the running machine's project dir.
		refused(t, nil, "holds "+m.dir+", the project directory of the machine "+m.name+": "+nested, filepath.Join(live.root, "p"))
		// A project with settings but no machine yet counts too: its
		// first start mounts its dir.
		s := newMachine(t, machineOpts{backend: "vm", distro: plan.Debian, role: "hfs"})
		// Its first line as setup writes it: it names the directory (the
		// harness's own line names none, and counts for nothing).
		if err := os.WriteFile(s.settingsFile(), []byte("# vmchamp setup for "+s.dir+"; change it with: vmchamp setup\n"+s.settings()), 0o644); err != nil {
			t.Fatal(err)
		}
		in := filepath.Join(s.dir, "in")
		if err := os.MkdirAll(in, 0o755); err != nil {
			t.Fatal(err)
		}
		refused(t, nil, "lies in "+s.dir+", the project directory of "+s.name+" (settings, no machine yet): nested projects are not allowed: remove its settings (vmchamp rm "+s.dir+")", in)
		s.releaseSlot()
	})

	st.check("root, home and above (HF-2)", func(t *testing.T) {
		refused(t, nil, "/ is the root directory", "/")
		refused(t, nil, live.home+" holds your home "+live.home, live.home)
		refused(t, nil, live.root+" holds your home "+live.home, live.root)
		refused(t, nil, "vmchamp's or ssh's own", filepath.Join(live.home, ".ssh"))
	})

	st.check("vmchamp's files through the project (NETD-6, HF-2)", func(t *testing.T) {
		// The config dir through a link in the project: it resolves to
		// the real one, outside; the machine could repoint the link.
		link := filepath.Join(m.dir, "cfglink")
		if err := os.Symlink(live.config, link); err != nil {
			t.Fatal(err)
		}
		refused(t, []string{"XDG_CONFIG_HOME=" + link}, "is reached through "+link+", which lies in the project directory "+m.dir)
		os.Remove(link)
		// A feature of the user's linked into /work.
		feat := filepath.Join(live.config, "vmchamp", "features", "hflink.toml")
		if err := os.MkdirAll(filepath.Dir(feat), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(m.dir, "f.toml"), feat); err != nil {
			t.Fatal(err)
		}
		refused(t, nil, feat+" is reached through "+filepath.Join(m.dir, "f.toml"))
		os.Remove(feat)
		// As it was: start goes on.
		m.start(t, startTimeout)
	})

	st.check("a colon in the project dir (HF-5)", func(t *testing.T) {
		dir := filepath.Join(live.root, "hf-a:b")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(dir))
		set := filepath.Join(live.config, "vmchamp", "projects", "hf-a-b-"+hex.EncodeToString(sum[:4])+".conf")
		s := strings.Replace(m.settings(), "name="+m.name+"\n", "", 1)
		if err := os.WriteFile(set, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(set)
		refused(t, nil, "the project directory "+dir+` has a ":" in its path, which no machine can mount at /work`, dir)
	})

	st.check("ssh agent (LV-2)", func(t *testing.T) {
		dir := filepath.Join(live.root, "hf-agent")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		sock := filepath.Join(dir, "sock")
		agent := exec.Command("ssh-agent", "-D", "-a", sock)
		if err := agent.Start(); err != nil {
			t.Fatalf("ssh-agent: %v", err)
		}
		defer func() { agent.Process.Kill(); agent.Wait() }()
		waitUntil(t, 10*time.Second, "the agent's socket", func() (bool, string) {
			_, err := os.Stat(sock)
			return err == nil, ""
		})
		key := filepath.Join(dir, "throwaway")
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "hf-throwaway", "-f", key).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v %s", err, out)
		}
		add := exec.Command("ssh-add", key)
		add.Env = append(os.Environ(), "SSH_AUTH_SOCK="+sock)
		if out, err := add.CombinedOutput(); err != nil {
			t.Fatalf("ssh-add: %v %s", err, out)
		}
		// The user's own config: vmchamp's entry first (the Include),
		// then a "Host *" that forwards the agent everywhere.
		user := filepath.Join(dir, "config")
		if err := os.WriteFile(user, []byte("Include "+m.sshConf()+"\nHost *\n  ForwardAgent yes\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		agentIn := func() string {
			ctx, cancel := context.WithTimeout(context.Background(), sshTimeout)
			defer cancel()
			c := exec.CommandContext(ctx, "ssh", "-F", user, "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", m.name,
				`echo "agent=${SSH_AUTH_SOCK:-none}"`)
			c.Env = append(append([]string{}, m.env...), "SSH_AUTH_SOCK="+sock)
			var out bytes.Buffer
			c.Stdout, c.Stderr = &out, &out
			if err := c.Run(); err != nil {
				t.Fatalf("ssh %s: %v\n%s", m.name, err, indent(out.String()))
			}
			return strings.TrimSpace(clean(out.String()))
		}
		if got := agentIn(); !strings.Contains(got, "agent=none") {
			t.Errorf("ssh_agent=false: the agent reached the machine: %q", got)
		}
		m.setSetting(t, "ssh_agent", "true")
		defer m.setSetting(t, "ssh_agent", "false")
		m.start(t, startTimeout)
		if got := agentIn(); strings.Contains(got, "agent=none") || !strings.Contains(got, "agent=/") {
			t.Errorf("ssh_agent=true: no agent in the machine: %q", got)
		}
		m.setSetting(t, "ssh_agent", "false")
		m.start(t, startTimeout)
		if got := agentIn(); !strings.Contains(got, "agent=none") {
			t.Errorf("ssh_agent=false again: the agent reached the machine: %q", got)
		}
	})

	st.check("key path quoted (HF-5)", func(t *testing.T) {
		// A HOME with a space and "%d" (ssh's token for the home):
		// vmchamp's key copied there, the entry printed for it.
		home := filepath.Join(live.root, "hf home%d")
		keys := filepath.Join(home, ".ssh", "vmchamp")
		if err := os.MkdirAll(keys, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"id_ed25519", "id_ed25519.pub"} {
			b, err := os.ReadFile(filepath.Join(live.home, ".ssh", "vmchamp", f))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(keys, f), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		// stdout only: the entry.
		sc := exec.Command(live.bin, "status", "--ssh-config")
		sc.Dir = m.dir
		sc.Env = append(append([]string{}, m.env...), "HOME="+home)
		var stderr bytes.Buffer
		sc.Stderr = &stderr
		b, err := sc.Output()
		out := string(b)
		if err != nil {
			t.Fatalf("status --ssh-config: %v\n%s%s", err, indent(out), indent(stderr.String()))
		}
		if !strings.Contains(out, `IdentityFile "`+strings.ReplaceAll(filepath.Join(keys, "id_ed25519"), "%", "%%")+`"`) {
			t.Errorf("the key's path not quoted:\n%s", indent(out))
		}
		conf := filepath.Join(home, "entry.conf")
		if err := os.WriteFile(conf, []byte(out), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), sshTimeout)
		defer cancel()
		c := exec.CommandContext(ctx, "ssh", "-F", conf, "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", m.name, "echo hf-in")
		c.Env = append(append([]string{}, m.env...), "HOME="+home)
		if b, err := c.CombinedOutput(); err != nil || !strings.Contains(string(b), "hf-in") {
			t.Errorf("ssh with the key under %q: %v\n%s", home, err, indent(string(b)))
		}
	})

	st.step("rm", func(t *testing.T) { rmAndCheck(t, m) })

	cloneGitSafe(t, deadline)
}

// cloneGitSafe (HF-3): hooks and core.fsmonitor a machine could have
// planted in the project's .git (it was mounted before clone was turned
// on) do not run in vmchamp's git on the host: start's push and status,
// pull's fetch and update-ref, rm's pull. A filter driver in the repo's
// own config stops pull, with the key named.
func cloneGitSafe(t *testing.T, deadline time.Time) {
	c := newMachine(t, machineOpts{backend: "vm", distro: plan.Debian, role: "hfc", clone: true})
	c.git(t, "init", "-q")
	os.WriteFile(filepath.Join(c.dir, "README"), []byte("from the host\n"), 0o644)
	c.git(t, "add", "README")
	c.git(t, "commit", "-q", "-m", "host commit")
	marker := filepath.Join(live.root, "hf-git-ran")
	prog := "#!/bin/sh\necho \"$0 $*\" >> " + marker + "\n"
	for _, h := range []string{"pre-push", "reference-transaction", "post-index-change", "post-checkout", "fsmonitor-watchman"} {
		if err := os.WriteFile(filepath.Join(c.dir, ".git", "hooks", h), []byte(prog), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fsm := filepath.Join(live.root, "hf-fsmonitor")
	if err := os.WriteFile(fsm, []byte(prog), 0o755); err != nil {
		t.Fatal(err)
	}
	c.git(t, "config", "core.fsmonitor", fsm)
	// Something not committed: start's status looks.
	os.WriteFile(filepath.Join(c.dir, "README"), []byte("changed\n"), 0o644)
	ran := func(t *testing.T, when string) {
		t.Helper()
		if b, err := os.ReadFile(marker); err == nil {
			t.Errorf("%s: planted programs ran on the host:\n%s", when, indent(string(b)))
		}
	}
	st := &stepper{t: t, deadline: deadline}
	if !st.step("clone start", func(t *testing.T) {
		out := c.start(t, startTimeout+buildTimeout)
		ran(t, "start")
		if !strings.Contains(out, "changes not committed stay on the host") {
			t.Logf("start said nothing of the change (status):\n%s", indent(out))
		}
	}) {
		return
	}
	st.check("clone pull", func(t *testing.T) {
		c.sh(t, `cd /work && git checkout -q -b feat && echo feat > feat.txt && git add feat.txt && git commit -q -m "machine commit"`)
		out := c.must(t, startTimeout, "pull")
		ran(t, "pull")
		if !strings.Contains(out, "feat") {
			t.Errorf("pull brought no feat:\n%s", indent(out))
		}
	})
	st.check("clone filter driver refused", func(t *testing.T) {
		c.git(t, "config", "filter.hf.clean", "sh -c 'echo filter >> "+marker+"'")
		out, err := c.run(t, startTimeout, "pull")
		if err == nil || !strings.Contains(out, "filter.hf.clean") {
			t.Errorf("pull with a filter driver in the repo's config: %v\n%s", err, indent(out))
		}
		ran(t, "pull with a filter driver")
		c.git(t, "config", "--unset", "filter.hf.clean")
	})
	st.step("clone rm", func(t *testing.T) {
		rmAndCheck(t, c)
		ran(t, "rm")
	})
}
