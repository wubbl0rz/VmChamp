// SPDX-License-Identifier: GPL-3.0-only
/*
 * vmchamp-gpuview: the dead keys of the host's keymap (hostkeys.c), for VNC
 * servers. SDL has no key code for a dead key (German ´ and ^, Shift+´ is
 * dead `), and a VNC server that gets no keysym types nothing. The machine
 * composes the character itself (´ e: é), so it gets the dead keysym.
 * macOS: mac_char and ck_dead do it.
 */
#ifndef HOSTKEYS_H
#define HOSTKEYS_H

#include <stdbool.h>
#include <stdint.h>

/* the modifiers that pick a key's level */
enum { HK_SHIFT = 1, HK_CAPS = 2, HK_LEVEL3 = 4, HK_LEVEL5 = 8 };

/* sym when it is a dead key's keysym (dead_grave ... dead_longsolidusoverlay),
 * else 0. 0xfe70 to 0xfe7a between them are AccessX's. */
static inline uint32_t hk_dead_sym(uint32_t sym)
{
	return (sym >= 0xfe50 && sym <= 0xfe6f) || (sym >= 0xfe80 && sym <= 0xfe93) ? sym : 0;
}

#ifdef __linux__
/* X11: display is Xlib's Display, keycode X's. The dead key's keysym with
 * mods (HK_*) in the layout in use now; 0: not a dead key. */
uint32_t hk_dead_x11(void *display, unsigned keycode, unsigned mods);

/* Wayland: watches the seat's keymap on SDL's wl_display (SDL's event loop
 * dispatches it). false: the compositor or its libraries cannot. */
bool hk_wayland_init(void *wl_display);
/* The same for an evdev key code. */
uint32_t hk_dead_wayland(unsigned evdev, unsigned mods);
void hk_wayland_quit(void);

/* The parts of the listener, for the unit test: a keymap as text, the
 * layout in use. */
bool hk_keymap(const char *text);
void hk_group(uint32_t group);
#endif

#endif
