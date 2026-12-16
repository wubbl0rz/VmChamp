#!/bin/sh
# Prints the sha256 of vmchamp-krun's own source: cmd/vmchamp-krun and
# internal/krun without tests, the entitlements and the patches of libkrun. VERSIONS records it, so
# a test sees a bundle older than its source.
set -eu
cd "$(dirname "$0")/../.."
for f in $(ls cmd/vmchamp-krun/*.go internal/krun/*.go | grep -v '_test\.go$' | LC_ALL=C sort) tools/vmassets-darwin/entitlements.plist $(ls tools/vmassets-darwin/patches/*.patch | LC_ALL=C sort); do
	printf '%s\n' "$f"
	cat "$f"
done | shasum -a 256 | cut -d' ' -f1
