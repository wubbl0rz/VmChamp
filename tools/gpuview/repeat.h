// SPDX-License-Identifier: GPL-3.0-only
/*
 * vmchamp-gpuview: which held key repeats. QEMU's and vmchamp-krun's guests
 * repeat a held key themselves; a VNC server does not, so the host's repeats
 * go to it (SourceOps.repeat): of the key pressed last, as X and Wayland do.
 *
 * Not repeated: modifiers and locks (pressing one keeps the key that
 * repeats), dead keys (an accent held a little too long would double), and
 * paste keys: one press pastes once.
 * Pure C without SDL: repeat_test.c is its unit test.
 */
#ifndef REPEAT_H
#define REPEAT_H

#include <stdbool.h>
#include <stdint.h>

#include "hostkeys.h"

typedef struct {
	unsigned evdev; /* the key that repeats; 0 none */
} Repeat;

/* a modifier or lock: ISO_Lock to ISO_Level5_Lock, Mode_switch, Num_Lock,
 * Scroll_Lock, Shift_L to Hyper_R */
static inline bool rp_modifier(uint32_t sym)
{
	return (sym >= 0xfe01 && sym <= 0xfe13) || sym == 0xff7e || sym == 0xff7f || sym == 0xff14 ||
		(sym >= 0xffe1 && sym <= 0xffee);
}

/* A key was pressed (not a repeat) as sym; once: it must not repeat. */
static inline void rp_down(Repeat *r, unsigned evdev, uint32_t sym, bool once)
{
	if (rp_modifier(sym))
		return;
	r->evdev = once || !sym || hk_dead_sym(sym) ? 0 : evdev;
}

static inline void rp_up(Repeat *r, unsigned evdev)
{
	if (r->evdev == evdev)
		r->evdev = 0;
}

/* The host repeats evdev: whether it goes on. */
static inline bool rp_repeats(const Repeat *r, unsigned evdev)
{
	return evdev && r->evdev == evdev;
}

#endif
