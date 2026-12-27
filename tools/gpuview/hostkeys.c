// SPDX-License-Identifier: GPL-3.0-only
/*
 * vmchamp-gpuview: the dead keys of the host's keymap, see hostkeys.h.
 * Linux only.
 *
 * X11: Xlib looks the key up in the server's keymap (it follows a changed
 * layout: SDL refreshes it on the server's notice). Wayland: SDL does not
 * give its keymap away, so this has a wl_keyboard of its own on SDL's
 * connection, only for the keymap and the layout in use; keys and
 * modifiers stay SDL's.
 *
 * The libraries are the ones SDL loaded (dlopen RTLD_NOLOAD), as in
 * wlshm.c: no link dependency, no headers of theirs.
 */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <stddef.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>

#include "hostkeys.h"

static bool sym(void *h, const char *name, void *to)
{
	*(void **)to = h ? dlsym(h, name) : NULL;
	return *(void **)to != NULL;
}

/* ---- X11 ---- */

#define X_SHIFT 0x01u
#define X_LOCK 0x02u
#define X_MOD3 0x20u /* level 5, where the keymap does not say */
#define X_MOD5 0x80u /* level 3 */
#define XK_LEVEL3 0xfe03ul
#define XK_LEVEL5 0xfe11ul
#define XKB_CORE_KBD 0x0100u

/* XkbStateRec (X11/extensions/XKBstr.h): its first member is the group in
 * use; the rest (18 bytes) only needs the room. */
typedef union {
	unsigned char group;
	unsigned long room[8];
} XkbState;

static struct {
	bool tried, ok;
	int (*lookup)(void *dpy, unsigned char keycode, unsigned mods, unsigned *used, unsigned long *keysym);
	int (*state)(void *dpy, unsigned device, XkbState *s);
	unsigned (*mods_of)(void *dpy, unsigned long keysym);
} X;

uint32_t hk_dead_x11(void *dpy, unsigned keycode, unsigned mods)
{
	if (!X.tried) {
		X.tried = true;
		void *h = dlopen("libX11.so.6", RTLD_NOW | RTLD_NOLOAD);
		X.ok = sym(h, "XkbLookupKeySym", &X.lookup) && sym(h, "XkbGetState", &X.state) &&
			sym(h, "XkbKeysymToModifiers", &X.mods_of);
	}
	if (!X.ok || !dpy || keycode < 8 || keycode > 255)
		return 0;
	unsigned m = 0, used = 0, l;
	if (mods & HK_SHIFT)
		m |= X_SHIFT;
	if (mods & HK_CAPS)
		m |= X_LOCK;
	if (mods & HK_LEVEL3)
		m |= (l = X.mods_of(dpy, XK_LEVEL3)) ? l : X_MOD5;
	if (mods & HK_LEVEL5)
		m |= (l = X.mods_of(dpy, XK_LEVEL5)) ? l : X_MOD3;
	XkbState s;
	memset(&s, 0, sizeof(s));
	if (X.state(dpy, XKB_CORE_KBD, &s) == 0)
		m |= (s.group & 3u) << 13; /* as in a key event's state */
	unsigned long k = 0;
	if (!X.lookup(dpy, (unsigned char)keycode, m, &used, &k))
		return 0;
	return hk_dead_sym((uint32_t)k);
}

/* ---- Wayland: the keymap ---- */

static struct {
	void *(*context_new)(int flags);
	void (*context_unref)(void *c);
	void *(*keymap_new)(void *c, const char *text, int format, int flags);
	void (*keymap_unref)(void *k);
	uint32_t (*mod_index)(void *k, const char *name);
	void *(*state_new)(void *k);
	void (*state_unref)(void *s);
	int (*update)(void *s, uint32_t dep, uint32_t lat, uint32_t lock, uint32_t gdep, uint32_t glat, uint32_t glock);
	uint32_t (*one_sym)(void *s, uint32_t key);
	bool tried, ok;
	void *ctx, *state;
	uint32_t shift, caps, level3, level5; /* masks */
	uint32_t group;
} K;

static bool xkb_load(void)
{
	if (K.tried)
		return K.ok;
	K.tried = true;
	void *h = dlopen("libxkbcommon.so.0", RTLD_NOW | RTLD_NOLOAD);
	K.ok = sym(h, "xkb_context_new", &K.context_new) && sym(h, "xkb_context_unref", &K.context_unref) &&
		sym(h, "xkb_keymap_new_from_string", &K.keymap_new) && sym(h, "xkb_keymap_unref", &K.keymap_unref) &&
		sym(h, "xkb_keymap_mod_get_index", &K.mod_index) && sym(h, "xkb_state_new", &K.state_new) &&
		sym(h, "xkb_state_unref", &K.state_unref) && sym(h, "xkb_state_update_mask", &K.update) &&
		sym(h, "xkb_state_key_get_one_sym", &K.one_sym);
	return K.ok;
}

static uint32_t mod_mask(void *keymap, const char *name)
{
	uint32_t i = K.mod_index(keymap, name);
	return i < 32 ? 1u << i : 0;
}

bool hk_keymap(const char *text)
{
	if (!xkb_load())
		return false;
	if (!K.ctx && !(K.ctx = K.context_new(0)))
		return false;
	if (K.state)
		K.state_unref(K.state);
	K.state = NULL;
	void *km = K.keymap_new(K.ctx, text, 1 /* text v1 */, 0);
	if (!km)
		return false;
	K.shift = mod_mask(km, "Shift");
	K.caps = mod_mask(km, "Lock");
	K.level3 = mod_mask(km, "Mod5"); /* as SDL reads them */
	K.level5 = mod_mask(km, "Mod3");
	K.state = K.state_new(km); /* holds the keymap */
	K.keymap_unref(km);
	return K.state != NULL;
}

void hk_group(uint32_t group)
{
	K.group = group;
}

uint32_t hk_dead_wayland(unsigned evdev, unsigned mods)
{
	if (!K.state)
		return 0;
	uint32_t m = (mods & HK_SHIFT ? K.shift : 0) | (mods & HK_LEVEL3 ? K.level3 : 0) |
		(mods & HK_LEVEL5 ? K.level5 : 0);
	K.update(K.state, m, 0, mods & HK_CAPS ? K.caps : 0, 0, 0, K.group);
	return hk_dead_sym(K.one_sym(K.state, evdev + 8));
}

/* ---- Wayland: a wl_keyboard of our own ---- */

struct wl_proxy;
struct wl_interface;

static struct {
	struct wl_proxy *(*marshal)(struct wl_proxy *p, uint32_t op, const struct wl_interface *i, uint32_t v,
		uint32_t flags, ...);
	int (*add_listener)(struct wl_proxy *p, void (**impl)(void), void *data);
	void (*destroy)(struct wl_proxy *p);
	uint32_t (*version)(struct wl_proxy *p);
	int (*flush)(void *d);
	const struct wl_interface *registry_if, *seat_if, *keyboard_if;
	void *dpy;
	struct wl_proxy *registry, *seat, *keyboard;
	uint32_t seat_name;
} W;

static void kb_keymap(void *d, struct wl_proxy *k, uint32_t format, int32_t fd, uint32_t size)
{
	(void)d, (void)k;
	if (format == 1 && size) {
		char *m = mmap(NULL, size, PROT_READ, MAP_PRIVATE, fd, 0);
		if (m != MAP_FAILED) {
			if (memchr(m, 0, size))
				hk_keymap(m);
			munmap(m, size);
		}
	}
	close(fd);
}

static void kb_enter(void *d, struct wl_proxy *k, uint32_t serial, struct wl_proxy *surface, void *keys)
{
	(void)d, (void)k, (void)serial, (void)surface, (void)keys;
}

static void kb_leave(void *d, struct wl_proxy *k, uint32_t serial, struct wl_proxy *surface)
{
	(void)d, (void)k, (void)serial, (void)surface;
}

static void kb_key(void *d, struct wl_proxy *k, uint32_t serial, uint32_t time, uint32_t key, uint32_t state)
{
	(void)d, (void)k, (void)serial, (void)time, (void)key, (void)state;
}

static void kb_modifiers(void *d, struct wl_proxy *k, uint32_t serial, uint32_t dep, uint32_t lat, uint32_t lock,
	uint32_t group)
{
	(void)d, (void)k, (void)serial, (void)dep, (void)lat, (void)lock;
	hk_group(group);
}

#define FN(f) ((void (*)(void))(f))
/* version 1 of the interfaces: no other events */
static void (*kb_listener[])(void) = { FN(kb_keymap), FN(kb_enter), FN(kb_leave), FN(kb_key), FN(kb_modifiers) };

static void seat_capabilities(void *d, struct wl_proxy *s, uint32_t caps)
{
	(void)d;
	bool has = caps & 2; /* keyboard */
	if (has && !W.keyboard) {
		W.keyboard = W.marshal(s, 1, W.keyboard_if, W.version(s), 0, NULL); /* get_keyboard */
		if (W.keyboard)
			W.add_listener(W.keyboard, kb_listener, NULL);
	} else if (!has && W.keyboard) {
		W.destroy(W.keyboard);
		W.keyboard = NULL;
	}
}

static void (*seat_listener[])(void) = { FN(seat_capabilities) };

static void reg_global(void *d, struct wl_proxy *r, uint32_t name, const char *iface, uint32_t v)
{
	(void)d, (void)v;
	if (W.seat || strcmp(iface, "wl_seat"))
		return;
	W.seat = W.marshal(r, 0, W.seat_if, 1, 0, name, "wl_seat", 1u, NULL); /* bind */
	W.seat_name = name;
	if (W.seat)
		W.add_listener(W.seat, seat_listener, NULL);
}

static void seat_gone(void)
{
	if (W.keyboard)
		W.destroy(W.keyboard);
	if (W.seat)
		W.destroy(W.seat);
	W.keyboard = W.seat = NULL;
}

static void reg_remove(void *d, struct wl_proxy *r, uint32_t name)
{
	(void)d, (void)r;
	if (W.seat && name == W.seat_name)
		seat_gone();
}

static void (*reg_listener[])(void) = { FN(reg_global), FN(reg_remove) };

bool hk_wayland_init(void *dpy)
{
	void *h = dlopen("libwayland-client.so.0", RTLD_NOW | RTLD_NOLOAD);
	/* wl_proxy_marshal_flags: libwayland 1.20 (2021) */
	if (!dpy || !xkb_load() || !sym(h, "wl_proxy_marshal_flags", &W.marshal) ||
		!sym(h, "wl_proxy_add_listener", &W.add_listener) || !sym(h, "wl_proxy_destroy", &W.destroy) ||
		!sym(h, "wl_proxy_get_version", &W.version) || !sym(h, "wl_display_flush", &W.flush) ||
		!sym(h, "wl_registry_interface", &W.registry_if) || !sym(h, "wl_seat_interface", &W.seat_if) ||
		!sym(h, "wl_keyboard_interface", &W.keyboard_if))
		return false;
	W.dpy = dpy;
	W.registry = W.marshal(dpy, 1, W.registry_if, W.version(dpy), 0, NULL); /* get_registry */
	if (!W.registry)
		return false;
	W.add_listener(W.registry, reg_listener, NULL);
	W.flush(dpy);
	return true;
}

void hk_wayland_quit(void)
{
	if (W.registry) {
		seat_gone();
		W.destroy(W.registry);
		W.registry = NULL;
	}
	if (K.state)
		K.state_unref(K.state);
	if (K.ctx)
		K.context_unref(K.ctx);
	K.state = K.ctx = NULL;
}
