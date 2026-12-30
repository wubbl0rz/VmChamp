//go:build krun && darwin && arm64

package main

/*
#cgo LDFLAGS: -lkrun -framework Hypervisor -liconv
#include <stdlib.h>
#include <libproc.h>
#include <sys/resource.h>
#include <libkrun.h>
*/
import "C"

import (
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"github.com/wubbl0rz/VmChamp/internal/krun"
)

// version is libkrun's, set by build.sh.
var version = "unknown"

// guestMAC is the NIC's address, the one QEMU gives its first NIC. netd has
// one guest, so it need not differ between vms.
var guestMAC = [6]C.uint8_t{0x52, 0x54, 0x00, 0x12, 0x34, 0x56}

// vm is a configured libkrun context.
type vm struct {
	ctx C.uint32_t
	// power is libkrun's eventfd (on macOS a pipe): a write presses the
	// guest's power button.
	power *os.File
	// console is written to by libkrun.
	console *os.File
	// screen: the display, keyboard and tablet; nil without Spec.Display.
	screen *screen
}

// check makes an error of a libkrun call's result: a negative errno.
func check(what string, r C.int32_t) error {
	if r < 0 {
		return fmt.Errorf("%s: %w", what, syscall.Errno(-r))
	}
	return nil
}

// newVM sets up s, without starting it.
func newVM(s krun.Spec, console *os.File) (*vm, error) {
	// Its log goes to stderr, whatever RUST_LOG says.
	C.krun_init_log(2, C.KRUN_LOG_LEVEL_WARN, C.KRUN_LOG_STYLE_NEVER, C.KRUN_LOG_OPTION_NO_ENV)
	if s.Nested {
		if p, err := probe(); err != nil || !p.Nested {
			return nil, fmt.Errorf("nested: not on this Mac (M3 or later, macOS 15 or later)")
		}
	}
	id := C.krun_create_ctx()
	if err := check("create", id); err != nil {
		return nil, err
	}
	v := &vm{ctx: C.uint32_t(id), console: console}

	// C strings live as long as the process.
	str := func(s string) *C.char { return C.CString(s) }
	var first error
	do := func(what string, r C.int32_t) {
		if err := check(what, r); err != nil && first == nil {
			first = err
		}
	}
	do("cpus and memory", C.krun_set_vm_config(v.ctx, C.uint8_t(s.CPUs), C.uint32_t(s.MemMiB)))
	do("kernel", C.krun_set_kernel(v.ctx, str(s.Kernel), C.KRUN_KERNEL_FORMAT_RAW, str(s.Initrd), str(s.Cmdline)))
	do("nested", C.krun_set_nested_virt(v.ctx, C.bool(s.Nested)))
	do("reset code", C.krun_set_reset_exit_code(v.ctx, krun.ExitReset))
	if s.Balloon {
		do("balloon", C.krun_set_balloon_free_page_reporting_mode(v.ctx, C.KRUN_FREE_PAGE_REPORTING_MODE_REPLACE))
	}

	// Only the serial port: the implicit virtio console would want stdin.
	do("console", C.krun_disable_implicit_console(v.ctx))
	do("serial port", C.krun_add_serial_console_default(v.ctx, -1, C.int(console.Fd())))

	for _, d := range s.Disks {
		// Never KRUN_SYNC_NONE: libkrun keeps a qcow2's tables in memory
		// until a flush, which the guest then cannot ask for: unless its
		// kernel resets the disk when it powers off (Debian 12's and Ubuntu
		// 22.04's do not), all it wrote is lost. RELAXED is fsync without
		// F_FULLFSYNC: cheap.
		format := C.KRUN_DISK_FORMAT_RAW
		if d.Qcow2 {
			format = C.KRUN_DISK_FORMAT_QCOW2
		}
		do("disk "+d.Path, C.krun_add_disk3(v.ctx, str(d.Serial), str(d.Path), C.uint32_t(format), C.bool(d.ReadOnly), false, C.KRUN_SYNC_RELAXED))
	}
	for _, sh := range s.Shares {
		do("share "+sh.Dir, C.krun_add_virtiofs3(v.ctx, str(sh.Tag), str(sh.Dir), 0, C.bool(sh.ReadOnly)))
	}

	// The implicit vsock device has TSI on when there is no NIC: the guest's
	// connections would be made by this process, past netd and every network
	// setting. An explicit one without TSI features has none of it.
	do("vsock", C.krun_disable_implicit_vsock(v.ctx))
	if len(s.Vsock) > 0 {
		do("vsock", C.krun_add_vsock(v.ctx, 0))
	}
	for _, p := range s.Vsock {
		os.Remove(p.Socket) // of an earlier boot; libkrun refuses one that exists
		do(fmt.Sprintf("vsock port %d", p.Port), C.krun_add_vsock_port2(v.ctx, C.uint32_t(p.Port), str(p.Socket), true))
	}
	if s.Net != "" {
		// The features make Linux use receive buffers of 64 KiB, which netd's
		// MTU needs: libkrun drops a frame that does not fit. None for the other
		// direction: netd wants whole frames with their checksums.
		const features = 1<<1 | 1<<7 // NET_FEATURE_GUEST_CSUM, NET_FEATURE_GUEST_TSO4
		do("network", C.krun_add_net_unixstream(v.ctx, str(s.Net), -1, &guestMAC[0], features, 0))
	}
	if s.Display != nil && first == nil {
		sc, err := addDisplay(v.ctx, s.Display)
		if err != nil {
			return nil, err
		}
		v.screen = sc
	}
	fd := C.krun_get_shutdown_eventfd(v.ctx)
	do("power button", fd)
	if first != nil {
		return nil, first
	}
	v.power = os.NewFile(uintptr(fd), "power")
	return v, nil
}

// powerdown presses the guest's power button. The guest's kernel needs
// gpio_keys, which Debian's cloud kernel lacks, and something that listens.
func (v *vm) powerdown() error {
	var one [8]byte
	binary.NativeEndian.PutUint64(one[:], 1)
	_, err := v.power.Write(one[:])
	return err
}

// start runs the vm in this thread. It returns only if that fails.
func (v *vm) start() error {
	r := C.krun_start_enter(v.ctx)
	runtime.KeepAlive(v)
	if err := check("start", r); err != nil {
		return err
	}
	return fmt.Errorf("start: libkrun returned %d", r)
}

func probe() (krun.Probe, error) {
	n := C.krun_check_nested_virt()
	if err := check("nested", n); err != nil {
		return krun.Probe{}, err
	}
	c := C.krun_get_max_vcpus()
	if err := check("cpus", c); err != nil {
		return krun.Probe{}, err
	}
	return krun.Probe{Libkrun: version, Nested: n == 1, MaxCPUs: int(c)}, nil
}

// stats: the footprint is what Activity Monitor calls memory.
func stats() (krun.Stats, error) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return krun.Stats{}, err
	}
	var ri C.struct_rusage_info_v4
	if r, err := C.proc_pid_rusage(C.int(os.Getpid()), C.RUSAGE_INFO_V4, (*C.rusage_info_t)(unsafe.Pointer(&ri))); r != 0 {
		return krun.Stats{}, err
	}
	return krun.Stats{
		CPU:      time.Duration(ru.Utime.Nano() + ru.Stime.Nano()),
		MemBytes: int64(ri.ri_phys_footprint),
	}, nil
}
