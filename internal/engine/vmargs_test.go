package engine

import (
	"strings"
	"testing"
)

func TestQemuArgsGolden(t *testing.T) {
	full := VMSpec{
		Name: "web", CPUs: 4, MemMiB: 4096,
		Kernel: "/m/vmlinuz", Initrd: "/m/initrd", Cmdline: "root=/dev/vda rw",
		Disks:      []VMDisk{{Path: "/m/root.raw"}, {Path: "/m/a,b.raw", ReadOnly: true, Serial: "vmchamp-data"}},
		NetSocket:  "/r/net.sock",
		Shares:     []VMShare{{Tag: "vol0", Dir: "/src"}, {Tag: "vol1", Socket: "/x/fs.sock", Dir: "/h"}},
		Vsock:      true,
		RuntimeDir: "/r", ConsoleLog: "/m/console.log", ConsoleCap: true,
	}
	min := VMSpec{
		Name: "b", CPUs: 1, MemMiB: 512, Nested: true,
		Kernel: "k", Initrd: "i", Cmdline: "c",
		Disks:      []VMDisk{{Path: "d"}},
		RuntimeDir: "/r", ConsoleLog: "/c",
	}
	tail := `-device pvpanic-pci
-action panic=shutdown
-sandbox on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny
`
	for _, tc := range []struct {
		name, vendor string
		spec         VMSpec
		want         string
	}{
		{"full", "AuthenticAMD", full, `-name web
-nodefaults
-no-user-config
-enable-kvm
-machine q35,sata=off,smbus=off,i8042=off,smm=off,vmport=off,pit=off,memory-backend=mem
-cpu host,svm=off
-smp 4
-m 4096M
-object memory-backend-memfd,id=mem,size=4096M,share=on
-kernel /m/vmlinuz
-initrd /m/initrd
-append root=/dev/vda rw
-global kvm-apic.vapic=false
-drive file=/m/root.raw,format=raw,if=none,id=disk0,cache=writeback,aio=threads,discard=unmap,detect-zeroes=unmap
-device virtio-blk-pci,drive=disk0,disable-legacy=on
-drive file=/m/a,,b.raw,format=raw,if=none,id=disk1,cache=writeback,aio=threads,discard=unmap,detect-zeroes=unmap,readonly=on
-device virtio-blk-pci,drive=disk1,disable-legacy=on,serial=vmchamp-data
-netdev stream,id=net0,server=off,addr.type=unix,addr.path=/r/net.sock,reconnect-ms=500
-device virtio-net-pci,netdev=net0,host_mtu=65520,romfile=,disable-legacy=on,ctrl_vlan=off,ctrl_rx_extra=off
-chardev socket,id=fs0,path=/r/fs-vol0.sock
-device vhost-user-fs-pci,chardev=fs0,tag=vol0
-chardev socket,id=fs1,path=/x/fs.sock
-device vhost-user-fs-pci,chardev=fs1,tag=vol1
-chardev socket,id=vsock,path=/r/vsock/vsock-vu.sock,reconnect-ms=100
-device vhost-user-vsock-pci,chardev=vsock,disable-legacy=on
-chardev socket,id=console,path=/r/console.sock
-serial chardev:console
` + tail + `-display none
-pidfile /r/qemu.pid
-qmp unix:/r/qmp.sock,server=on,wait=off
-qmp unix:/r/qmp-stats.sock,server=on,wait=off`},
		{"min", "GenuineIntel", min, `-name b
-nodefaults
-no-user-config
-enable-kvm
-machine q35,sata=off,smbus=off,i8042=off,smm=off,vmport=off,pit=off,memory-backend=mem
-cpu host
-smp 1
-m 512M
-object memory-backend-memfd,id=mem,size=512M,share=on
-kernel k
-initrd i
-append c
-global kvm-apic.vapic=false
-drive file=d,format=raw,if=none,id=disk0,cache=writeback,aio=threads,discard=unmap,detect-zeroes=unmap
-device virtio-blk-pci,drive=disk0,disable-legacy=on
-serial file:/c
` + tail + `-display none
-pidfile /r/qemu.pid
-qmp unix:/r/qmp.sock,server=on,wait=off
-qmp unix:/r/qmp-stats.sock,server=on,wait=off`},
	} {
		a := qemuArgs(tc.spec, tc.vendor)
		// pair each option with its value, one per line
		var lines []string
		for i := 0; i < len(a); i++ {
			if i+1 < len(a) && !strings.HasPrefix(a[i+1], "-") {
				lines = append(lines, a[i]+" "+a[i+1])
				i++
			} else {
				lines = append(lines, a[i])
			}
		}
		if got := strings.Join(lines, "\n"); got != tc.want {
			t.Errorf("%s:\n got:\n%s\nwant:\n%s", tc.name, got, tc.want)
		}
	}
}

// A layer VM's disk (NoFlush) ignores the guest's flushes; others keep
// writeback.
func TestQemuArgsNoFlush(t *testing.T) {
	a := strings.Join(qemuArgs(VMSpec{Disks: []VMDisk{{Path: "d", NoFlush: true}, {Path: "e"}}}, "AuthenticAMD"), " ")
	if !strings.Contains(a, "file=d,format=raw,if=none,id=disk0,cache=unsafe,") ||
		!strings.Contains(a, "file=e,format=raw,if=none,id=disk1,cache=writeback,") {
		t.Fatal(a)
	}
}

func TestQemuArgsIntelNotNested(t *testing.T) {
	a := strings.Join(qemuArgs(VMSpec{Disks: []VMDisk{{Path: "d"}}}, "GenuineIntel"), " ")
	if !strings.Contains(a, "-cpu host,vmx=off ") {
		t.Fatal(a)
	}
}

func TestCheckSpec(t *testing.T) {
	ok := VMSpec{Name: "a", CPUs: 1, MemMiB: 512, Kernel: "k", Initrd: "i", Disks: []VMDisk{{Path: "d"}}, RuntimeDir: "/r", ConsoleLog: "/c"}
	if err := checkSpec(ok); err != nil {
		t.Fatal(err)
	}
	bad := ok
	bad.RuntimeDir = "/r,x"
	if checkSpec(bad) == nil {
		t.Fatal("comma accepted")
	}
	bad = ok
	bad.Shares = []VMShare{{Tag: "vol0"}}
	if checkSpec(bad) == nil {
		t.Fatal("share without dir accepted")
	}
	bad = ok
	bad.Disks = nil
	if checkSpec(bad) == nil {
		t.Fatal("no disk accepted")
	}
}

func TestVirtiofsdArgs(t *testing.T) {
	got := strings.Join(virtiofsdArgs(VMShare{Tag: "vol0", Dir: "/src"}, "/r/fs-vol0.sock"), " ")
	if want := "--socket-path=/r/fs-vol0.sock --shared-dir=/src --sandbox=namespace"; got != want {
		t.Fatalf("got %s", got)
	}
	got = strings.Join(virtiofsdArgs(VMShare{Tag: "vmchamp", Dir: "/c/guestbin/ab", ReadOnly: true}, "/r/fs-vmchamp.sock"), " ")
	if want := "--socket-path=/r/fs-vmchamp.sock --shared-dir=/c/guestbin/ab --sandbox=namespace --readonly"; got != want {
		t.Fatalf("read-only: got %s", got)
	}
}

func TestKernelCmdline(t *testing.T) {
	got, err := KernelCmdline(" root=/dev/vda rw ", map[string]string{"vmchamp.user": "max", "vmchamp.a": "x y", "quiet": ""})
	if err != nil {
		t.Fatal(err)
	}
	if want := `root=/dev/vda rw quiet vmchamp.a="x y" vmchamp.user=max`; got != want {
		t.Fatalf("got %s", got)
	}
	if got, _ := KernelCmdline("", map[string]string{"a": "b"}); got != "a=b" {
		t.Fatalf("got %q", got)
	}
	for _, kv := range []map[string]string{{"a b": "c"}, {"a": `x"y`}, {"": "x"}, {"a": "x\ny"}} {
		if _, err := KernelCmdline("", kv); err == nil {
			t.Errorf("%q accepted", kv)
		}
	}
	if _, err := KernelCmdline(strings.Repeat("x", 2047), nil); err != nil {
		t.Errorf("2047 bytes: %v", err)
	}
	if _, err := KernelCmdline(strings.Repeat("x", 2041), map[string]string{"k": "vvvv"}); err == nil {
		t.Error("2048 bytes accepted")
	}
}

// TestQemuArgsSurface: no PIT, and every virtio-pci device that has the
// property is modern only (security audit, "Surface we could disable");
// virtio-net's VLAN and extra receive-mode commands are off.
func TestQemuArgsSurface(t *testing.T) {
	s := VMSpec{
		Name: "web", CPUs: 2, MemMiB: 1024, Kernel: "k", Initrd: "i", Cmdline: "c",
		Disks:      []VMDisk{{Path: "a"}, {Path: "b", Serial: "x"}},
		NetSocket:  "/r/net.sock",
		Shares:     []VMShare{{Tag: "t", Dir: "/d"}},
		Vsock:      true,
		Balloon:    true,
		RuntimeDir: "/r", ConsoleLog: "/c",
	}
	a := qemuArgs(s, "GenuineIntel")
	n := 0
	for i, v := range a {
		if i == 0 {
			continue
		}
		switch a[i-1] {
		case "-machine":
			if !strings.Contains(","+v+",", ",pit=off,") {
				t.Errorf("-machine %s: the PIT is on", v)
			}
		case "-device":
			dev, _, _ := strings.Cut(v, ",")
			if !strings.HasPrefix(dev, "virtio-") && !strings.HasPrefix(dev, "vhost-user-") {
				continue
			}
			n++
			if dev == "vhost-user-fs-pci" {
				continue // modern only, no such property
			}
			if !strings.Contains(v+",", ",disable-legacy=on,") {
				t.Errorf("-device %s: legacy virtio on", v)
			}
			if dev == "virtio-net-pci" && (!strings.Contains(v+",", ",ctrl_vlan=off,") || !strings.Contains(v+",", ",ctrl_rx_extra=off,")) {
				t.Errorf("-device %s: VLAN or extra rx control on", v)
			}
		}
	}
	if n != 6 { // 2 disks, NIC, share, vsock, balloon
		t.Errorf("%d virtio devices, want 6: %q", n, a)
	}
}
