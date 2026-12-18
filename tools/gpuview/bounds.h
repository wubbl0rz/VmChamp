// SPDX-License-Identifier: GPL-3.0-or-later
/*
 * bounds.h: the checks of sizes and rects that come from a source (the
 * machine's side: QEMU's D-Bus display, a VNC server), in 64-bit so that
 * no sum overflows. Shared by the core and the sources, no SDL; the unit
 * test is bounds_test.c (gpuview_bounds_test.go).
 */
#ifndef BOUNDS_H
#define BOUNDS_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#include "view.h"

/* Whether the rect x y w h lies in a W x H frame (empty rects too). */
static inline bool rect_in(int64_t x, int64_t y, int64_t w, int64_t h, int64_t W, int64_t H)
{
	return x >= 0 && y >= 0 && w >= 0 && h >= 0 && x <= W && w <= W - x && y <= H && h <= H - y;
}

/* Whether w x h is a frame size the viewer takes: 1 to MAX_DIM each. */
static inline bool dim_ok(int64_t w, int64_t h)
{
	return w > 0 && h > 0 && w <= MAX_DIM && h <= MAX_DIM;
}

/* v in 0..MAX_DIM: a damage rect's number from a source. */
static inline int clamp_dim(int64_t v)
{
	return v < 0 ? 0 : v > MAX_DIM ? MAX_DIM : (int)v;
}

/* The bytes of frame data a source may have waiting for the core
 * (view_queued); beyond, it holds back what changed and sends it when the
 * core caught up. One command alone always goes (a frame of MAX_DIM). */
#define QUEUE_MAX ((size_t)256 << 20)

static inline bool queue_room(size_t queued, size_t len)
{
	return queued == 0 || (len <= QUEUE_MAX && queued <= QUEUE_MAX - len);
}

/* Whether a mapping of len bytes fits a file of size bytes: a regular
 * file (a memfd) must be that long, else reading past its end is SIGBUS;
 * a file that tells no size (0, not regular: a dmabuf of an older kernel)
 * is taken. */
static inline bool map_fits(bool regular, int64_t size, uint64_t len)
{
	if (!regular && size <= 0)
		return true;
	return size >= 0 && len <= (uint64_t)size;
}

#endif
