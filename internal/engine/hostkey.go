package engine

// Pinned ssh host keys (audit VM-F3): vmchamp makes each machine's ed25519
// host key on the host and records the public key where the machine cannot
// change it (HostKeyLabel). The in-process client and ssh (StrictHostKeyChecking,
// own known_hosts) check it, so a local user who grabs a machine's 127.0.0.1
// port gets no login, typed secret or agent.
//
// The private key reaches the machine unreadable to other host users:
//   - vm: a read-only raw disk (serial plan.HostKeySerial) from a 0600 file
//     in the 0700 runtime dir, installed by vmchamp-boot before sshd. Not the
//     kernel command line: /proc/<qemu>/cmdline is world-readable.
//   - container: uploaded via the engine's archive API before first start;
//     the host does not keep it.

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

// HostKeyLabel is the machine's ssh host key as an authorized_keys line.
const HostKeyLabel = "vmchamp.hostkey"

// guestHostKey is the host key's path in the machine.
const guestHostKey = "/etc/ssh/ssh_host_ed25519_key"

// newHostKey makes an ed25519 key pair: OpenSSH PEM and authorized_keys line.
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

// HostKey is m's pinned host key (HostKeyLabel).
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

// KnownHosts is the known_hosts line of m's host key under alias (HostKeyAlias).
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

// setVMHostKey makes a host key: private in dir, public in s.Labels (caller saves).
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

// writeHostKeyDisk writes the private key, NUL-padded to whole sectors, as a
// 0600 raw disk in the runtime dir run.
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

// hostKeyDisk is writeHostKeyDisk's disk in run.
func hostKeyDisk(run string) VMDisk {
	return VMDisk{Path: filepath.Join(run, vmHostKeyDisk), ReadOnly: true, Serial: plan.HostKeySerial}
}

// uploadHostKey puts priv (0600) and pub into the created container name.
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
