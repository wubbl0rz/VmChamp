// SPDX-License-Identifier: GPL-3.0-or-later
/*
 * The display socket of a vm machine on macOS: vmchamp-krun (the vm
 * process, cmd/vmchamp-krun/display.go) serves it, vmchamp-gpuview
 * (src_krun.c) connects to it. Both include this file.
 *
 * A Unix stream socket in the machine's runtime dir, mode 0600; the
 * helper takes only a peer of its own uid (getpeereid). One viewer at a
 * time: a new connection replaces the old one, which is closed.
 *
 * Messages are KdMsg records, 32 bytes, in host byte order (both ends run
 * on the same Mac). A file descriptor comes with KD_SCANOUT only, as
 * SCM_RIGHTS on the record's first byte.
 *
 * Frames: the guest's scanout is one shared memory object per
 * configuration (shm_open, unlinked at once), stride*h bytes, which
 * libkrun writes into directly; KD_UPDATE says which rect changed. There
 * is no handshake per frame: the viewer reads the rect when it paints
 * (latest wins, like QEMU's D-Bus ScanoutMap), the helper never waits for
 * the viewer and merges damage the viewer has not been sent yet.
 *
 * helper -> viewer
 *   KD_HELLO    a = KD_VERSION, b = scanout count
 *   KD_SCANOUT  a = scanout, b = w, c = h, d = stride, e = format
 *               (KRUN_DISPLAY_FORMAT_*), fd = the frame's memory; the
 *               viewer maps stride*h bytes read-only. The whole frame
 *               counts as changed.
 *   KD_UPDATE   a = scanout, b = x, c = y, d = w, e = h
 *   KD_DISABLE  a = scanout: no picture (the guest turned it off)
 * viewer -> helper
 *   KD_KEY      a = Linux evdev key code, b = 1 down / 0 up
 *   KD_ABS      a = x, b = y, both 0..KD_ABS_MAX over the whole scanout
 *   KD_BUTTON   a = KD_BTN_*, b = 1 down / 0 up
 *   KD_WHEEL    a = (int32_t) vertical steps (+ = up), b = (int32_t) horizontal
 *   KD_SIZE     a = w, b = h (pixels), c = w, d = h (mm): the window; the
 *               helper asks the guest for that mode (display change event),
 *               0 x 0 = no wish
 */
#ifndef KRUN_DISPLAY_PROTO_H
#define KRUN_DISPLAY_PROTO_H

#include <stdint.h>

#define KD_VERSION 1
#define KD_ABS_MAX 32767

enum {
	KD_HELLO = 1,
	KD_SCANOUT,
	KD_UPDATE,
	KD_DISABLE,
	KD_KEY = 32,
	KD_ABS,
	KD_BUTTON,
	KD_WHEEL,
	KD_SIZE,
};

enum { KD_BTN_LEFT, KD_BTN_RIGHT, KD_BTN_MIDDLE, KD_BTN_SIDE, KD_BTN_EXTRA };

typedef struct {
	uint32_t type;
	uint32_t a, b, c, d, e, f, g;
} KdMsg;

_Static_assert(sizeof(KdMsg) == 32, "KdMsg is 32 bytes");

#endif
