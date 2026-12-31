package plan

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// kernelBox runs a vmKernelScript with its paths in a temp dir, stubs for the
// tools, and $r as the running kernel.
type kernelBox struct {
	t      *testing.T
	dir    string
	script string
	run    string // uname -r's
}

func newKernelBox(t *testing.T, tool vmKernelTool) *kernelBox {
	t.Helper()
	for _, c := range []string{"sh", "flock", "sha256sum"} {
		if _, err := exec.LookPath(c); err != nil {
			t.Skip("no " + c)
		}
	}
	dir := t.TempDir()
	b := &kernelBox{t: t, dir: dir, run: "1.0"}
	for _, d := range []string{"bin", "boot", "usr/lib/modules", "run", "var/log", "etc/dracut.conf.d"} {
		os.MkdirAll(filepath.Join(dir, d), 0o755)
	}
	s := vmKernelScript(tool)
	for _, p := range []string{"/boot/", "/usr/lib/modules", "/run/", "/var/log/", "/var/lib/pacman", "/etc/dracut"} {
		s = strings.ReplaceAll(s, p, dir+p)
	}
	s = strings.Replace(s, "export PATH=", "export PATH="+dir+"/bin:", 1)
	b.script = filepath.Join(dir, "vm-kernel")
	os.WriteFile(b.script, []byte(s), 0o755)
	mk := "#!/bin/sh\n[ ! -e " + dir + "/broken ] || exit 1\necho \"$0 $*\" >> " + dir + "/log\nfor a; do o=$a; done\n"
	b.bin("mkinitcpio", mk+`echo "initrd $2" > "$o"`+"\n")
	b.bin("dracut", mk+`echo "initrd $3" > "$2"`+"\n")
	b.bin("update-initramfs", mk+`echo "initrd $3" > `+dir+`/boot/initrd.img-$3`+"\n")
	b.bin("depmod", "#!/bin/sh\n")
	b.bin("sync", "#!/bin/sh\n")
	b.bin("modinfo", "#!/bin/sh\n[ \"$3\" != virtio_mmio ]\n")
	b.bin("rpm", "#!/bin/sh\n[ ! -e "+dir+"/rpmbusy ] || case $* in *uname-r*) exit 1 ;; esac\n"+
		"case $* in *uname-r*) for m in "+dir+"/usr/lib/modules/*; do echo \"kernel-modules-core-uname-r ${m##*/}\"; done ;; esac\n")
	b.bin("dpkg-query", "#!/bin/sh\ncase $1 in -S) echo \"linux-image: $2\" ;; *) cat "+dir+"/dpkg ;; esac\n")
	os.WriteFile(filepath.Join(dir, "dpkg"), []byte("installed"), 0o644)
	return b
}

func (b *kernelBox) bin(name, s string) {
	os.WriteFile(filepath.Join(b.dir, "bin", name), []byte(s), 0o755)
}

// exec runs the script and returns its stdout and stderr.
func (b *kernelBox) exec(args ...string) (string, string) {
	b.t.Helper()
	b.bin("uname", "#!/bin/sh\necho "+b.run+"\n")
	cmd := exec.Command("sh", append([]string{b.script}, args...)...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		b.t.Fatalf("%v: %v\n%s", args, err, errOut.String())
	}
	return out.String(), errOut.String()
}

func (b *kernelBox) write(path, s string) {
	b.t.Helper()
	p := filepath.Join(b.dir, path)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b *kernelBox) has(path string) bool {
	_, err := os.Stat(filepath.Join(b.dir, path))
	return err == nil
}

// release is the one --id names; its line and --send must fit together.
func (b *kernelBox) release() string {
	b.t.Helper()
	id, _ := b.exec("--id")
	f := strings.Fields(id)
	if len(f) == 0 {
		return ""
	}
	sent, _ := b.exec("--send")
	kernel, initrd := "kernel "+f[1], "initrd "+f[1]+"\n"
	if want := fmt.Sprintf("1 %s %s %d %x %d %x\n", f[1], f[2], len(kernel), sha256.Sum256([]byte(kernel)), len(initrd), sha256.Sum256([]byte(initrd))); id != want {
		b.t.Errorf("id %q, want %q", id, want)
	}
	if sent != kernel+initrd {
		b.t.Errorf("sent %q", sent)
	}
	return f[1]
}

func (b *kernelBox) made() int {
	s, _ := os.ReadFile(filepath.Join(b.dir, "log"))
	return bytes.Count(s, []byte("\n"))
}

func TestVMKernelScript(t *testing.T) {
	for _, c := range []struct {
		name string
		tool vmKernelTool
	}{{"initramfs-tools", initramfsToolsKernel}, {"dracut", dracutKernel}, {"mkinitcpio", mkinitcpioKernel}} {
		t.Run(c.name, func(t *testing.T) {
			b := newKernelBox(t, c.tool)
			deb := c.name == "initramfs-tools"
			install := func(v string) {
				b.write("usr/lib/modules/"+v+"/modules.dep", "")
				if deb {
					b.write("boot/vmlinuz-"+v, "kernel "+v)
				} else {
					b.write("usr/lib/modules/"+v+"/vmlinuz", "kernel "+v)
				}
			}
			if b.exec(); b.release() != "" {
				t.Error("a kernel out of nothing")
			}
			install("1.0")
			b.exec("--build")
			if r := b.release(); r != "1.0" {
				t.Fatalf("made %q", r)
			}
			// Nothing new, nothing made.
			b.exec()
			b.exec("--start")
			if n := b.made(); n != 1 {
				t.Errorf("made %d times", n)
			}
			// By version, not by name.
			install("1.10")
			install("1.9")
			if deb {
				// Unpacked, not configured yet.
				b.write("dpkg", "unpacked")
				if b.exec(); b.release() != "1.0" {
					t.Error("took a kernel dpkg is not done with")
				}
				b.write("dpkg", "installed")
			}
			if c.name == "dracut" {
				b.write("rpmbusy", "")
				if b.exec("--start"); b.release() != "1.0" {
					t.Error("took a kernel whose modules rpm is not done with")
				}
				os.Remove(filepath.Join(b.dir, "rpmbusy"))
			}
			if c.name == "mkinitcpio" {
				b.write("var/lib/pacman/db.lck", "")
				if b.exec("--start"); b.release() != "1.0" {
					t.Error("took a kernel in the middle of a transaction")
				}
				os.Remove(filepath.Join(b.dir, "var/lib/pacman/db.lck"))
			}
			// An initramfs that fails changes nothing.
			b.write("broken", "")
			if _, e := b.exec(); !strings.Contains(e, "no initramfs for the kernel 1.10") || b.release() != "1.0" {
				t.Errorf("broken: %q, %s", e, b.release())
			}
			os.Remove(filepath.Join(b.dir, "broken"))
			if _, e := b.exec(); !strings.Contains(e, "kernel 1.10 is ready") || b.release() != "1.10" {
				t.Errorf("%q, %s", e, b.release())
			}
			// Its modules without its image are no installed kernel.
			b.write("usr/lib/modules/2.0/modules.dep", "")
			if b.exec(); b.release() != "1.10" {
				t.Error("took modules for a kernel")
			}
			n := b.made()
			if b.exec("--again"); b.made() == n && !deb {
				t.Error("--again made nothing")
			}
			if c.name == "dracut" {
				conf, _ := os.ReadFile(filepath.Join(b.dir, "etc/dracut.conf.d/vmchamp.conf"))
				if s := string(conf); !strings.HasPrefix(s, "hostonly=\"no\"\nadd_drivers+=\"  virtio_pci virtio_blk ") {
					t.Errorf("dracut's config: %s", s)
				}
			}
		})
	}
}

// pacman deletes the running kernel's modules: they stay until a start runs
// the new kernel.
func TestVMKernelKeepsModules(t *testing.T) {
	b := newKernelBox(t, mkinitcpioKernel)
	const mods = "usr/lib/modules/"
	b.write(mods+"1.0/vmlinuz", "kernel 1.0")
	b.write(mods+"1.0/kernel/nft.ko", "nft")
	b.exec("--build")
	upgrade := func(from, to string) {
		b.exec("--pre")
		os.Remove(filepath.Join(b.dir, mods+from+"/vmlinuz"))
		os.RemoveAll(filepath.Join(b.dir, mods+from+"/kernel"))
		b.write(mods+to+"/vmlinuz", "kernel "+to)
		b.write(mods+to+"/kernel/nft.ko", "nft "+to)
		b.exec()
	}
	b.exec("--pre")
	b.write("var/lib/pacman/db.lck", "")
	if b.exec("--start"); !b.has(mods + ".vmchamp-keep/1.0/kernel/nft.ko") {
		t.Error("a start in the middle of an upgrade threw the kept modules away")
	}
	os.Remove(filepath.Join(b.dir, "var/lib/pacman/db.lck"))
	upgrade("1.0", "2.0")
	if !b.has(mods+"1.0/kernel/nft.ko") || b.has(mods+"1.0/vmlinuz") || b.has(mods+".vmchamp-keep") || b.release() != "2.0" {
		t.Fatalf("after the first upgrade: %s", b.release())
	}
	// A second one before the restart, and starts that still run 1.0.
	upgrade("2.0", "3.0")
	b.exec("--start")
	if !b.has(mods+"1.0/kernel/nft.ko") || b.has(mods+"2.0/kernel") || b.release() != "3.0" {
		t.Fatalf("after the second upgrade: %s", b.release())
	}
	// A transaction that did not touch the kernel.
	b.run = "3.0"
	b.exec("--pre")
	b.exec()
	if !b.has(mods+"3.0/vmlinuz") || b.has(mods+".vmchamp-keep") {
		t.Error("the installed kernel's dir changed")
	}
	if !b.has(mods + "1.0/kernel") {
		t.Error("only a start clears up")
	}
	b.exec("--start")
	if b.has(mods+"1.0") || !b.has(mods+"3.0/kernel/nft.ko") {
		t.Error("the old modules stay, or the new ones went")
	}
	// Back to an older one: the kept dir is newer, but no kernel.
	upgrade("3.0", "2.5")
	if b.release() != "2.5" {
		t.Errorf("a downgrade gives %s", b.release())
	}
}
