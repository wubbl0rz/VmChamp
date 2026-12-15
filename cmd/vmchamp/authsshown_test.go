package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/sshagent"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// sshOwnTest isolates vmchamp auth ssh: its AuthDir short (sockets), a
// real ssh-agent killed at the end, no buttons on the desktop.
func sshOwnTest(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ssh-agent"); err != nil {
		t.Skip("no ssh-agent")
	}
	dir, err := os.MkdirTemp("", "oa")
	if err != nil {
		t.Fatal(err)
	}
	// The keys' records too: a setup of the test's own, never the user's
	// config dir (go test ./... wrote ~/.config/vmchamp/ssh-keys).
	t.Setenv(project.DirEnv, filepath.Join(dir, "v"))
	if recs, err := sshRecords(); err != nil || !strings.HasPrefix(recs.Dir, dir+"/") {
		t.Fatalf("the keys' records are in %s (%v), not in the test's dir %s", recs.Dir, err, dir)
	}
	old := authDir
	authDir = func() (string, error) {
		return filepath.Join(dir, "auth"), os.MkdirAll(filepath.Join(dir, "auth"), 0o700)
	}
	t.Cleanup(func() {
		if up, err := sshUpstream(); err == nil && up.Pid() != "" {
			exec.Command("kill", up.Pid()).Run()
		}
		authDir = old
		os.RemoveAll(dir)
	})
}

// testKeyFile writes an ed25519 key without a passphrase and its .pub.
func testKeyFile(t *testing.T, dir, name string) (string, string) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	blk, err := ssh.MarshalPrivateKey(priv, name)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(dir, 0o700)
	path := filepath.Join(dir, name)
	os.WriteFile(path, pem.EncodeToMemory(blk), 0o600)
	s, _ := ssh.NewSignerFromKey(priv)
	os.WriteFile(path+".pub", ssh.MarshalAuthorizedKey(s.PublicKey()), 0o644)
	return path, sshagent.Fingerprint(s.PublicKey())
}

// auth ssh add records the key, loads it, gives it to the machine (auth
// = ssh); rm takes it away and forgets a key no
// machine has.
func TestSSHAddRm(t *testing.T) {
	sshOwnTest(t)
	p := isolatedProject(t)
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Auth: []string{"claude"}})
	keys := filepath.Join(t.TempDir(), "ssh")
	key, fp := testKeyFile(t, keys, "github")
	ctx := context.Background()
	var b strings.Builder
	if err := sshAdd(ctx, &b, p.Dir, key, "", true); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, "added key github to "+p.Name+" · fingerprint "+fp+" · asks before each use") {
		t.Errorf("add said:\n%s", out)
	}
	s := machineSettings(p)
	if !slices.Equal(s.Auth, []string{"claude", "ssh"}) || !slices.Equal(s.SSHKeys, []string{"github:confirm"}) {
		t.Errorf("settings: %q %q", s.Auth, s.SSHKeys)
	}
	up, _ := sshUpstream()
	if !up.Loaded()[fp] {
		t.Error("not loaded")
	}
	al, err := sshAllowed(p)
	if err != nil || len(al) != 1 || al[0].Name != "github" || !al[0].Confirm || al[0].Fingerprint != fp {
		t.Errorf("allowed: %+v %v", al, err)
	}
	if a := agentFor(p, s); !strings.HasSuffix(a.sock, "/auth/ssh/m-"+p.Name+".sock") {
		t.Errorf("agent: %+v", a)
	}

	// The same name with another key, the same key under another name:
	// refused.
	other, _ := testKeyFile(t, filepath.Join(t.TempDir(), "o"), "github")
	if err := sshAdd(ctx, &b, p.Dir, other, "", false); err == nil || !strings.Contains(err.Error(), "a key github is there already") {
		t.Errorf("other key, same name: %v", err)
	}
	if err := sshAdd(ctx, &b, p.Dir, key, "gh2", false); err == nil || !strings.Contains(err.Error(), "there already as github") {
		t.Errorf("same key, other name: %v", err)
	}

	// The status names the key, loaded, and no secret.
	b.Reset()
	var r authReport
	fakeAuthMachines(t, nil)
	if err := sshOwnStatus(ctx, &b, &r); err != nil {
		t.Fatal(err)
	}
	if out := b.String(); !strings.HasPrefix(out, "ssh  agent ready · 1 key loaded · the vmchamp ssh agent, chosen keys\n") ||
		!strings.Contains(out, "github  ed25519  "+fp[:19]+"…  loaded  "+key) {
		t.Errorf("status:\n%s", out)
	}

	// rm: the last machine with it: forgotten and unloaded.
	b.Reset()
	if err := sshRm(ctx, &b, p.Dir, "github"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "removed key github from "+p.Name+" · at once · no machine has it now") {
		t.Errorf("rm said:\n%s", b.String())
	}
	if up.Loaded()[fp] {
		t.Error("still loaded")
	}
	recs, _ := sshRecords()
	if all, _ := recs.All(); len(all) != 0 {
		t.Errorf("records left: %v", all)
	}
}

// A key in a folder a machine has is refused: the project dir, a mount.
func TestSSHKeyPathOK(t *testing.T) {
	p := isolatedProject(t)
	mount := t.TempDir()
	mustSave(t, p, &settings.Settings{Name: p.Name, Backend: engine.BackendContainer, Mounts: mount})
	in, _ := testKeyFile(t, filepath.Join(p.Dir, "keys"), "k")
	if err := sshKeyPathOK(in); err == nil || !strings.Contains(err.Error(), "which a machine has") {
		t.Errorf("in the project: %v", err)
	}
	inMount, _ := testKeyFile(t, mount, "k")
	if err := sshKeyPathOK(inMount); err == nil {
		t.Error("in a mount: taken")
	}
	ok, _ := testKeyFile(t, filepath.Join(t.TempDir(), "ssh"), "k")
	if err := sshKeyPathOK(ok); err != nil {
		t.Errorf("elsewhere: %v", err)
	}
	// Others may write to a dir on its way.
	open := filepath.Join(t.TempDir(), "open")
	k, _ := testKeyFile(t, open, "k")
	os.Chmod(open, 0o777)
	if err := sshKeyPathOK(k); err == nil || !strings.Contains(err.Error(), "others may write") {
		t.Errorf("world-writable dir: %v", err)
	}
}

func TestKeyNameOf(t *testing.T) {
	for in, want := range map[string]string{"/h/.ssh/id_ed25519": "id_ed25519", "/h/My Key.Pem": "my-key-pem", "/h/.hidden": "hidden"} {
		if got := keyNameOf(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

// F9: start without a terminal and a key with a passphrase stops, naming
// vmchamp auth ssh load; ssh-add runs without a terminal to ask on, also
// where the test has one.
func TestStartSSHKeysNoTerminal(t *testing.T) {
	sshOwnTest(t)
	dir := filepath.Join(t.TempDir(), "ssh")
	plain, _ := testKeyFile(t, dir, "plain")
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	blk, _ := ssh.MarshalPrivateKeyWithPassphrase(priv, "locked", []byte("secret"))
	locked := filepath.Join(dir, "locked")
	os.WriteFile(locked, pem.EncodeToMemory(blk), 0o600)
	sg, _ := ssh.NewSignerFromKey(priv)
	os.WriteFile(locked+".pub", ssh.MarshalAuthorizedKey(sg.PublicKey()), 0o644)
	recs, err := sshRecords()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{plain, locked} {
		pk, _ := sshagent.PublicKey(k)
		if err := recs.Put(sshagent.Record{Name: filepath.Base(k), Path: k, Fingerprint: sshagent.Fingerprint(pk)}); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	var b strings.Builder
	s := &settings.Settings{Auth: []string{"ssh"}, SSHKeys: []string{"plain"}}
	if err := startSSHKeys(ctx, &b, s); err != nil {
		t.Fatalf("plain: %v\n%s", err, b.String())
	}
	s.SSHKeys = []string{"locked", "plain", "unknown"}
	err = startSSHKeys(ctx, &b, s)
	if err == nil || !strings.Contains(err.Error(), "1 key of the machine not loaded (no terminal to ask for a passphrase): vmchamp auth ssh load") {
		t.Errorf("locked: %v", err)
	}
	if !strings.Contains(b.String(), "key unknown is not known to vmchamp") {
		t.Errorf("said:\n%s", b.String())
	}
}

// self uninstall stops the vmchamp ssh agent, so no key stays loaded
// after it (weekly4-F4), and says so in its list and its report.
func TestUninstallStopsAgent(t *testing.T) {
	sshOwnTest(t)
	ctx := context.Background()
	up, err := sshUpstream()
	if err != nil {
		t.Fatal(err)
	}
	key, _ := testKeyFile(t, filepath.Join(t.TempDir(), "ssh"), "plain")
	pk, _ := sshagent.PublicKey(key)
	rec := sshagent.Record{Name: "plain", Path: key, Fingerprint: sshagent.Fingerprint(pk)}
	var b strings.Builder
	if err := up.Load(ctx, rec, []sshagent.Record{rec}, nil, nil, &b, &b); err != nil {
		t.Fatalf("load: %v\n%s", err, b.String())
	}
	pid := up.Pid()
	pl := &uninstallPlan{home: t.TempDir()}
	pl.planAgent()
	if pl.agent == nil || pl.agentKeys != 1 {
		t.Fatalf("the plan: agent %v, %d keys", pl.agent, pl.agentKeys)
	}
	if l := ui.Plain(strings.Join(pl.lines(), "\n")); !strings.Contains(l, "    the vmchamp ssh agent · 1 key loaded") {
		t.Errorf("the list:\n%s", l)
	}
	var out strings.Builder
	if err := runUninstall(ctx, pl, false, true, false, nil, &out); err != nil {
		t.Fatal(err)
	}
	if s := ui.Plain(out.String()); !strings.Contains(s, "stopped the vmchamp ssh agent · 1 key loaded") {
		t.Errorf("the report:\n%s", s)
	}
	if up.Alive() {
		t.Error("the agent still answers")
	}
	if err := exec.Command("kill", "-0", pid).Run(); err == nil {
		t.Errorf("ssh-agent %s still runs", pid)
	}
	for _, f := range []string{up.Sock(), filepath.Join(up.Dir, "agent.pid")} {
		if _, err := os.Stat(f); err == nil {
			t.Errorf("%s is still there", f)
		}
	}
	// None running: nothing in the list, no error.
	pl = &uninstallPlan{home: t.TempDir()}
	pl.planAgent()
	if pl.agent != nil {
		t.Error("a stopped agent is in the plan")
	}
}

// The agent server's own lines leave the bridge's log; other lines of the
// standard logger stay.
func TestAgentLogFilter(t *testing.T) {
	var got []string
	f := agentLogFilter{func(format string, a ...any) { got = append(got, fmt.Sprintf(format, a...)) }}
	f.Write([]byte("agent 17: refused by vmchamp\n"))
	f.Write([]byte("something else\n"))
	if !slices.Equal(got, []string{"something else"}) {
		t.Errorf("%q", got)
	}
}
