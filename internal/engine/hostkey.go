package engine

// The machine's ssh host key, pinned (audit VM-F3). vmchamp makes each
// machine's ed25519 host key on the host when it makes the machine, and
// records the public key on the machine (HostKeyLabel: the vm state, the
// container's labels, which nothing in the machine can change). Every ssh
// vmchamp runs checks the machine's key against it: the in-process
// client (SSHTarget.HostKey) and ssh itself through the entry vmchamp
// writes (StrictHostKeyChecking yes, a known_hosts of the machine's
// own). So a local user who takes a machine's port on 127.0.0.1 (or a
// stale entry's) gets no login, no typed secret and no ssh agent. A
// machine made anew gets a new key, and the entry the new one.
//
// The private key gets into the machine on a way no other user of the
// host can read:
//   - vm: a read-only raw disk of its own (serial plan.HostKeySerial),
//     a file in the runtime dir (0600, 0700 dir), which vmchamp-boot
//     installs as /etc/ssh/ssh_host_ed25519_key at every boot, before
//     sshd. Not the kernel command line: /proc/<qemu>/cmdline is
//     world-readable. The host keeps it in the machine's dir (0600).
//   - container: copied into the created container through the engine's
//     API before its first start (the engine's archive upload), not on a
//     command line; the host does not keep it.

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	docker "github.com/fsouza/go-dockerclient"
	"golang.org/x/crypto/ssh"

	"github.com/wubbl0rz/VmChamp/internal/fsutil"
	"github.com/wubbl0rz/VmChamp/internal/plan"
)

// HostKeyLabel is the machine's ssh host key, as an authorized_keys line
// (ssh-ed25519 AAAA...), made by vmchamp when it made the machine.
const HostKeyLabel = "vmchamp.hostkey"

// guestHostKey is the host key's place in the machine (sshd's HostKey).
const guestHostKey = "/etc/ssh/ssh_host_ed25519_key"

// newHostKey is a new ed25519 key pair: the private key in OpenSSH's PEM
// format, the public one as an authorized_keys line.
func newHostKey(comment string) (priv []byte, pub string, err error) {
	pk, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	blk, err := ssh.MarshalPrivateKey(sk, comment)
	if err != nil {
		return nil, "", err
	}
	sp, err := ssh.NewPublicKey(pk)
	if err != nil {
		return nil, "", err
	}
	return pem.EncodeToMemory(blk), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))), nil
}

// HostKey is the pinned host key of m (HostKeyLabel); an error if it has
// none (made by an older vmchamp: make it anew).
func HostKey(m *Machine) (ssh.PublicKey, error) {
	return parseHostKey(m.Name, m.Labels[HostKeyLabel])
}

func parseHostKey(name, line string) (ssh.PublicKey, error) {
	if line == "" {
		return nil, fmt.Errorf("%s has no pinned ssh host key (made by an older vmchamp): make it anew (vmchamp rm, then vmchamp start)", name)
	}
	k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return nil, fmt.Errorf("%s: its pinned ssh host key: %w", name, err)
	}
	return k, nil
}

// KnownHosts is the known_hosts line of m's host key under alias (the
// HostKeyAlias of its ssh entry).
func KnownHosts(m *Machine, alias string) (string, error) {
	k, err := HostKey(m)
	if err != nil {
		return "", err
	}
	return alias + " " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))) + "\n", nil
}

// vmHostKeyFile is the private host key in a vm machine's dir.
const vmHostKeyFile = "ssh_host_ed25519_key"

// vmHostKeyDisk is the host key's disk in the runtime dir (vmBoot).
const vmHostKeyDisk = "hostkey.img"

// setVMHostKey makes a new host key for the vm machine s in dir: the
// private key in dir, the public one in s's labels (saved by the
// caller).
func setVMHostKey(dir string, s *vmState) error {
	priv, pub, err := newHostKey(s.Name)
	if err != nil {
		return err
	}
	if err := fsutil.WriteFile(filepath.Join(dir, vmHostKeyFile), priv, 0o600); err != nil {
		return err
	}
	if s.Labels == nil {
		s.Labels = map[string]string{}
	}
	s.Labels[HostKeyLabel] = pub
	return nil
}

// writeHostKeyDisk writes the raw disk that brings the private host key
// of the machine in dir to its boot: the PEM, padded with NULs to whole
// sectors; in the runtime dir run, 0600.
func writeHostKeyDisk(dir, run string) error {
	b, err := os.ReadFile(filepath.Join(dir, vmHostKeyFile))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s has no ssh host key (made by an older vmchamp): make it anew (vmchamp rm, then vmchamp start)", filepath.Base(dir))
	}
	if err != nil {
		return err
	}
	if len(b) > hostKeyDiskSize {
		return fmt.Errorf("%s: host key too large", dir)
	}
	img := make([]byte, hostKeyDiskSize)
	copy(img, b)
	return fsutil.WriteFile(filepath.Join(run, vmHostKeyDisk), img, 0o600)
}

// hostKeyDiskSize is the host key disk's size: 8 sectors.
const hostKeyDiskSize = 4096

// hostKeyDisk is the boot's disk of writeHostKeyDisk, in run.
func hostKeyDisk(run string) VMDisk {
	return VMDisk{Path: filepath.Join(run, vmHostKeyDisk), ReadOnly: true, Serial: plan.HostKeySerial}
}

// uploadHostKey puts priv, with its public key pub, into the created
// container name as its ed25519 host key (root's, 0600; the public one
// 0644), through the engine's archive upload.
func uploadHostKey(ctx context.Context, cli *docker.Client, name string, priv []byte, pub string) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	now := time.Now()
	for _, f := range []struct {
		name string
		mode int64
		data []byte
	}{
		{filepath.Base(guestHostKey), 0o600, priv},
		{filepath.Base(guestHostKey) + ".pub", 0o644, []byte(pub + "\n")},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.data)), ModTime: now, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		if _, err := tw.Write(f.data); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	err := cli.UploadToContainer(name, docker.UploadToContainerOptions{InputStream: &buf, Path: filepath.Dir(guestHostKey), Context: ctx})
	if err != nil {
		return fmt.Errorf("putting the ssh host key into %s: %w", name, err)
	}
	return nil
}
