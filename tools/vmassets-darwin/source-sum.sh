#!/bin/sh
# Prints the sha256 of a helper's own source. VERSIONS records both, so a
# test sees a bundle older than its source.
#   (none)  vmchamp-krun: cmd/vmchamp-krun and internal/krun without tests,
#           the entitlements and the patches of libkrun and imago
#   usbd    vmchamp-usbd: cmd/vmchamp-usbd, internal/usbd (with iokit and
#           libusb), internal/usbip and internal/usb without tests
#   gpuview vmchamp-gpuview: tools/gpuview without src_dbus.c, wlshm.c
#           and hostkeys.c (Linux only) and the unit tests, and the
#           patches of libvncclient (tools/viewer-static/patches)
set -eu
cd "$(dirname "$0")/../.."
if [ "${1:-}" = gpuview ]; then
	files=$(ls tools/gpuview/*.[chm] | grep -v -e '/src_dbus\.c$' -e '/wlshm\.c$' -e '/hostkeys\.c$' -e '_test\.c$' | LC_ALL=C sort)
	files="$files $(ls tools/viewer-static/patches/*.patch 2>/dev/null | LC_ALL=C sort)"
elif [ "${1:-}" = usbd ]; then
	files=$(ls cmd/vmchamp-usbd/*.go internal/usbd/*.go internal/usbd/iokit/*.go internal/usbd/iokit/*.[hm] \
		internal/usbd/libusb/*.go internal/usbd/libusb/*.[hc] internal/usbip/*.go internal/usb/*.go |
		grep -v '_test\.go$' | LC_ALL=C sort)
else
	files="$(ls cmd/vmchamp-krun/*.go internal/krun/*.go | grep -v '_test\.go$' | LC_ALL=C sort) tools/vmassets-darwin/entitlements.plist $(ls tools/vmassets-darwin/patches/*.patch tools/vmassets-darwin/patches/imago/*.patch | LC_ALL=C sort)"
fi
# shasum on a Mac; sha256sum where there is none (tools/release.sh checks
# the record on Linux): the same sum.
sum() { if command -v shasum >/dev/null; then shasum -a 256; else sha256sum; fi; }
for f in $files; do
	printf '%s\n' "$f"
	cat "$f"
done | sum | cut -d' ' -f1
