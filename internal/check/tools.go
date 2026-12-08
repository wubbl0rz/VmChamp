package check

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"

	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// Tools checks what vmchamp runs on the host: ssh and ssh-keygen (the
// editor is vmchamp-open's to tell), and its ssh key and root key (the Include in ~/.ssh/config is
// start's to put in). Only their problems show; what is fine is not worth a
// line, so the section's one line is vmchamp's version (self status's header).
// Nothing is created: a missing key is the first start's to make.
func Tools(e *Env) Section {
	s := Section{Title: "version"}
	_, sshErr := exec.LookPath("ssh")
	s.Items = append(s.Items, sshItem(sshErr))

	key := keyState{}
	if e != nil && e.Home != "" {
		key = statKey(filepath.Join(runcfg.SSHDir(e.Home), "id_ed25519"))
	}
	// The root key (ssh root.NAME.vmchamp): $XDG_DATA_HOME, not the home.
	root := keyState{}
	if dir, err := project.KeysDir(); err == nil {
		root = statKey(runcfg.RootKeyFile(dir))
	}
	root.label = "root key"
	_, keygenErr := exec.LookPath("ssh-keygen")
	s.Items = append(s.Items, keygenItem(keygenErr, key.exists && root.exists))

	if e == nil || e.Home == "" {
		s.Items = append(s.Items, Item{Status: Warn, Label: "ssh key", Detail: "no home directory to look in", Hint: "set $HOME"})
	} else {
		s.Items = append(s.Items, keyItem(key))
	}
	if root.path != "" {
		s.Items = append(s.Items, keyItem(root))
	}

	bi, _ := debug.ReadBuildInfo()
	s.Items = append(s.Items, buildItem(bi))
	return s
}

func sshItem(err error) Item {
	if err != nil {
		return Item{Status: Fail, Label: "ssh", Detail: "not found",
			Hint: "install the OpenSSH client (e.g. sudo apt install openssh-client)"}
	}
	return Item{Status: OK, Label: "ssh"}
}

// keygenItem: start needs ssh-keygen only to make the key, so without a key
// it is a Fail, with one a Warn.
func keygenItem(err error, haveKey bool) Item {
	switch {
	case err == nil:
		return Item{Status: OK, Label: "ssh-keygen"}
	case haveKey:
		return Item{Status: Warn, Label: "ssh-keygen", Detail: "not found",
			Hint: "only needed for a new key: install the OpenSSH client"}
	}
	return Item{Status: Fail, Label: "ssh-keygen", Detail: "not found",
		Hint: "install the OpenSSH client (e.g. sudo apt install openssh-client)"}
}

// keyState is what keyItem needs to know about vmchamp's key.
type keyState struct {
	label  string // "": ssh key
	path   string
	exists bool
	err    error // of stat, other than not existing
	perm   fs.FileMode
	pub    bool // the .pub is there too
	pubErr error
}

func statKey(path string) keyState {
	k := keyState{path: path}
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return k
	} else if err != nil {
		k.err = err
		return k
	}
	k.exists, k.perm = true, fi.Mode().Perm()
	_, err = os.Stat(path + ".pub")
	k.pub = err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		k.pubErr = err
	}
	return k
}

func keyItem(k keyState) Item {
	it := Item{Label: cmp.Or(k.label, "ssh key")}
	switch {
	case k.err != nil:
		it.Status, it.Detail = Warn, k.err.Error()
	case !k.exists:
		it.Status = Info // the first start makes it
	case k.pubErr != nil:
		it.Status, it.Detail = Warn, k.pubErr.Error()
	case !k.pub:
		it.Status, it.Detail = Fail, k.path+".pub missing"
		it.Hint = "ssh-keygen -y -f " + k.path + " > " + k.path + ".pub"
	case k.perm&0o077 != 0:
		it.Status, it.Detail = Warn, fmt.Sprintf("%s is %04o, ssh refuses it", k.path, k.perm)
		it.Hint = "chmod 600 " + k.path
	default:
		it.Status = OK
	}
	return it
}

// buildItem says which vmchamp this is: its version as everywhere
// (version.String: "1.4.2", "dev-42e8f90c1a2b"), and the Go it was built
// with as Detail.
func buildItem(bi *debug.BuildInfo) Item {
	it := Item{Status: Info, Label: "vmchamp", Brief: version.String()}
	if bi != nil {
		it.Detail = bi.GoVersion
	}
	return it
}
