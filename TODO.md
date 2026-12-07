# TODO

## arm64 (Raspberry Pi among others)

State: the code builds for arm64 (`GOARCH=arm64 go build ./...`, `go vet`
pass). Container machines should work on arm64 but are untested on real
hardware. The vm backend is off on purpose: `vmReady` is amd64 only
(internal/engine/backend.go:42, vmstatus.go:159). No arm64 release exists.

### Step 1: a container-only arm64 release (small to medium)

- [ ] CI: `GOARCH=arm64 go build ./... && go vet ./...`; unit tests under
      qemu-user (`go test -exec qemu-aarch64`) or on an arm64 runner;
      container e2e on an arm64 runner or a Pi.
- [ ] tools/release.sh: loop over amd64 and arm64 (`arch=amd64` at
      line 69, artifacts at 383-412): two `vmchamp-linux-*`, both in one
      `SHA256SUMS`, one minisign signature. arm64 without vmassets for now.
- [ ] tools/sources.sh: cover both arches (reads only
      vmassets-amd64.versions, Alpine index fixed to x86_64).
- [ ] `self upgrade` needs nothing: it picks `vmchamp-linux-$GOARCH`
      (internal/upgrade/release.go:66).

### Step 2: the vm backend on arm64 (medium to large, mostly validation)

- [ ] Build and record the arm64 vmassets bundle
      (`tools/qemu-static/build.sh arm64`; devices/aarch64.mak exists,
      never built or booted). Best on a native arm64 machine: under
      binfmt it is very slow.
- [ ] internal/engine/vmassets_arm64.go (go:embed of
      vmassets-arm64.tar.xz), like vmassets_amd64.go.
- [ ] QEMU argv per arch (internal/engine/vmargs.go):
      `qemuBin` (line 16), `-machine virt,gic-version=host` instead of
      q35, no `kvm-apic` global, `-cpu host` stays. Unit tests on the argv
      with the arch as a parameter.
- [ ] Console per arch: `ttyAMA0` instead of `ttyS0`
      (internal/plan/vm.go:59, internal/engine/bootstrap.go:533).
- [ ] Builder kernel for arm64: `builderKernels["arm64"]` is empty
      (bootstrap.go:42-52); flip bootstrap_test.go:69.
- [ ] Boot each distro's vm base on arm64. Debian and Ubuntu should be
      fine; Fedora and Alma ship EFI zboot kernels: check that the bundled
      QEMU loads them with `-kernel`. Arch and CachyOS have no arm64 images
      and are refused already.
- [ ] TestMachineRev: an arm64 golden (it skips off amd64 today).
- [ ] Flip `vmReady` for arm64; fix the help and hints that say x86-64,
      VT-x/AMD-V, kvm_intel/kvm_amd (setup.txt:113-116, backend.go:46,
      check/host.go:244); nested is unavailable on arm64.
- [ ] tools/upkeep.sh: check the arm64 bundle too.

### Step 3: arm64 machines on an x86-64 host (emulated, feature)

A project setting (e.g. `arch = arm64`) for machines of another arch:
for testing arm64 software without arm64 hardware. Emulated, so slow
(roughly 5-20 times slower than KVM, estimate); setup and status should
say so.

- [ ] Containers (small to medium, do first): the engine's binfmt and
      qemu-user run `--platform linux/arm64` images. Pull images for the
      machine's arch, not runtime.GOARCH (internal/engine/oci.go:26); the
      vmchamp binary in the machine must be the arm64 one (today it is
      always the host's: containerboot.go, guestbin.go). Check binfmt is
      registered and say what to install if not.
- [ ] VMs (medium to large): a second QEMU in the bundle,
      `qemu-system-aarch64` with TCG (the bundled one is host-arch only and
      `--disable-tcg`; adds roughly 10-20 MB, estimate). Argv
      `-accel tcg -cpu max` with the arm64 parts of step 2 (`virt`,
      `ttyAMA0`). virtiofsd and the vsock helper run on the host, so they stay
      the host's arch.
- [ ] arm64 bases on x86: the builder is an x86 vm, so an arm64 base is
      built emulated too (very slow), or with the engine's buildx and
      binfmt for container bases.
- [ ] The release then carries the arm64 guest binary inside the amd64
      one (the download grows by roughly the binary's size).
- [ ] Settings, setup, help (`arch`), status shows the arch; e2e for an
      emulated container and vm.
- Side effect for step 2: with this, the arm64 vm path can be developed
  and tested on x86 before a Pi is at hand.

### Raspberry Pi specifics (to verify on hardware)

- Pi 5: Raspberry Pi OS uses 16K pages by default (kernel_2712.img);
  `kernel=kernel8.img` gives 4K. Test vms and containers with both; maybe a
  setup check (`getconf PAGESIZE`).
- GIC-400 (GICv2) on Pi 4 and 5: `gic-version=host` (or 2).
- Memory: the builder takes 2-4 GiB plus 3 GiB for the bootstrap, the host
  keeps 2 GiB. The vm backend is realistic on 8 and 16 GB boards only;
  setup should warn below.
- Older Raspberry Pi OS has the cgroup memory controller off
  (`cgroup_enable=memory` in cmdline.txt); `cgroupHint` reports it.
- No nested virtualization on the Pi.
- VM tests need real KVM: the bundled QEMU has no TCG (`--disable-tcg`),
  so nothing vm-related runs under emulation until step 3. A Pi 5 with 8
  or 16 GB is the test machine.
