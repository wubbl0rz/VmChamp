// SPDX-License-Identifier: GPL-3.0-or-later
/*
 * vmchamp-gpuview: drawing without GL on Wayland, see wlshm.h.
 *
 * Why: SDL 3 has no software framebuffer on Wayland, so a host without a
 * GPU drew every frame whole with Mesa's llvmpipe (3-4 cores for a moving
 * window). Here the rows that changed are copied into shared memory and
 * only they are damaged: the compositor uploads just those.
 *
 * Why a sub-surface: SDL damages its whole wl_surface at every frame
 * callback of its own, so a buffer on SDL's surface would always reach
 * the compositor whole. SDL's surface keeps a 1x1 black buffer, scaled to
 * the window by its viewport (SDL sets the destination; required here);
 * the frame is on a synchronized sub-surface on top of it, its own
 * viewport scales our buffer (window pixels) to the window's logical
 * size: fractional scaling as SDL does it for GL. The sub-surface takes no
 * input (empty input region): pointer and keyboard stay SDL's, and so do
 * the cursor, the decorations, fullscreen and the keyboard grab. Each
 * frame commits the sub-surface, then SDL's surface (that applies ours
 * and what SDL changed, as a GL swap would: resize acks).
 *
 * Buffers: up to three (the compositor may hold two), each a memfd of its
 * own. A buffer that comes back is brought up to the last frame by
 * copying what changed since it was shown (a short history of the damaged
 * rects), then the core draws the new rows into it.
 *
 * libwayland: the one SDL loaded (dlopen RTLD_NOLOAD), its symbols by
 * dlsym: no link dependency; wl_proxy_marshal_flags needs libwayland
 * 1.20 (2021); older: GL.
 */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <errno.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>

#include <wayland-util.h>

#include "wlshm.h"

struct wl_proxy;
struct wl_display;

#define DESTROY 1 /* WL_MARSHAL_FLAG_DESTROY */
#define SHM_XRGB8888 1
#define NBUF 3
#define HIST 8
#define MAXR 16

static struct {
	struct wl_proxy *(*marshal)(struct wl_proxy *p, uint32_t op, const struct wl_interface *i, uint32_t v,
		uint32_t flags, ...);
	int (*add_listener)(struct wl_proxy *p, void (**impl)(void), void *data);
	void (*destroy)(struct wl_proxy *p);
	uint32_t (*version)(struct wl_proxy *p);
	int (*roundtrip)(struct wl_display *d);
	int (*flush)(struct wl_display *d);
	const struct wl_interface *registry, *compositor, *subcompositor, *subsurface, *surface, *region, *shm,
		*shm_pool, *buffer, *callback;
} L;

/* wp_viewporter (stable viewporter.xml): no header of it here */
static const struct wl_interface vp_viewport_if;
static const struct wl_interface *vp_types[2];
static const struct wl_message vp_viewporter_req[] = { { "destroy", "", NULL }, { "get_viewport", "no", vp_types } };
static const struct wl_interface vp_viewporter_if = { "wp_viewporter", 1, 2, vp_viewporter_req, 0, NULL };
static const struct wl_interface *vp_null[4];
static const struct wl_message vp_viewport_req[] = { { "destroy", "", NULL }, { "set_source", "ffff", vp_null },
	{ "set_destination", "ii", vp_null } };
static const struct wl_interface vp_viewport_if = { "wp_viewport", 1, 3, vp_viewport_req, 0, NULL };

typedef struct {
	struct wl_proxy *buf;
	uint8_t *px;
	size_t len;
	int w, h;
	bool used, busy, stale;
	Uint64 seq; /* the frame it holds; 0 none */
	SDL_Surface *s;
} Buf;

static struct {
	struct wl_display *dpy;
	struct wl_proxy *registry, *compositor, *subcompositor, *shm, *viewporter;
	uint32_t compositor_v;
	struct wl_proxy *parent, *surface, *sub, *viewport, *frame;
	struct wl_proxy *pbuf; /* SDL's surface: 1x1 black */
	bool mapped;
	int lw, lh; /* the viewport's destination as set */
	Buf b[NBUF * 2];
	Buf *cur, *last;
	Uint64 seq;
	struct {
		int n;
		SDL_Rect r[MAXR];
	} hist[HIST];
	Uint32 wake;
	bool debug, warned;
} W;

/* VMCHAMP_GPUVIEW_DEBUG=1: each step on stderr. */
#define DBG(...) \
	do { \
		if (W.debug) \
			fprintf(stderr, "wl_shm: " __VA_ARGS__); \
	} while (0)

#define P(x) ((struct wl_proxy *)(x))
#define VER(p) L.version(p)
/* a request without a new object */
#define REQ(p, op, ...) L.marshal(p, op, NULL, VER(p), 0, __VA_ARGS__)
#define REQ0(p, op) L.marshal(p, op, NULL, VER(p), 0)
#define DEL(p, op) L.marshal(p, op, NULL, VER(p), DESTROY)
/* a request that makes a new object of interface i */
#define NEW(p, op, i, ...) L.marshal(p, op, i, VER(p), 0, NULL, ##__VA_ARGS__)

static void wake(void)
{
	SDL_Event e = { .type = W.wake };
	SDL_PushEvent(&e);
}

static void reg_global(void *d, struct wl_proxy *r, uint32_t name, const char *iface, uint32_t v)
{
	(void)d;
	struct wl_proxy **to = NULL;
	const struct wl_interface *i = NULL;
	uint32_t want = 1;
	if (!strcmp(iface, "wl_compositor")) {
		to = &W.compositor, i = L.compositor, want = v < 4 ? v : 4;
		W.compositor_v = want;
	} else if (!strcmp(iface, "wl_subcompositor"))
		to = &W.subcompositor, i = L.subcompositor;
	else if (!strcmp(iface, "wl_shm"))
		to = &W.shm, i = L.shm;
	else if (!strcmp(iface, "wp_viewporter"))
		to = &W.viewporter, i = &vp_viewporter_if;
	if (!to || *to)
		return;
	*to = L.marshal(r, 0, i, want, 0, name, i->name, want, NULL);
	DBG("bound %s %u (offered %u)%s\n", iface, want, v, *to ? "" : ": failed");
}

static void reg_remove(void *d, struct wl_proxy *r, uint32_t name)
{
	(void)d, (void)r, (void)name;
}

static void (*reg_listener[])(void) = { (void (*)(void))reg_global, (void (*)(void))reg_remove };

static void buf_free(Buf *b)
{
	if (b->buf)
		DEL(b->buf, 0);
	SDL_DestroySurface(b->s);
	if (b->px)
		munmap(b->px, b->len);
	if (W.last == b)
		W.last = NULL;
	if (W.cur == b)
		W.cur = NULL;
	memset(b, 0, sizeof(*b));
}

static void buf_release(void *d, struct wl_proxy *buf)
{
	(void)buf;
	Buf *b = d;
	b->busy = false;
	if (b->stale)
		buf_free(b);
	wake();
}

static void (*buf_listener[])(void) = { (void (*)(void))buf_release };

static void frame_done(void *d, struct wl_proxy *cb, uint32_t t)
{
	(void)d, (void)t;
	L.destroy(cb);
	W.frame = NULL;
	wake();
}

static void (*frame_listener[])(void) = { (void (*)(void))frame_done };

/* A wl_buffer of w x h XRGB8888 on a memfd of its own; px mapped. */
static struct wl_proxy *shm_buffer(int w, int h, uint8_t **px, size_t *len)
{
	size_t n = (size_t)w * h * 4;
	int fd = memfd_create("vmchamp-gpuview", MFD_CLOEXEC);
	if (fd < 0)
		return NULL;
	if (ftruncate(fd, (off_t)n) < 0) {
		close(fd);
		return NULL;
	}
	void *m = mmap(NULL, n, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
	if (m == MAP_FAILED) {
		close(fd);
		return NULL;
	}
	struct wl_proxy *pool = NEW(W.shm, 0, L.shm_pool, fd, (int32_t)n);
	close(fd);
	if (!pool) {
		munmap(m, n);
		return NULL;
	}
	struct wl_proxy *b = NEW(pool, 0, L.buffer, 0, w, h, w * 4, SHM_XRGB8888);
	DEL(pool, 1);
	if (!b) {
		munmap(m, n);
		return NULL;
	}
	*px = m;
	*len = n;
	return b;
}

static Buf *buf_new(int w, int h)
{
	for (int i = 0; i < NBUF * 2; i++) {
		Buf *b = &W.b[i];
		if (b->used)
			continue;
		b->buf = shm_buffer(w, h, &b->px, &b->len);
		if (!b->buf)
			return NULL;
		b->s = SDL_CreateSurfaceFrom(w, h, SDL_PIXELFORMAT_XRGB8888, b->px, w * 4);
		if (!b->s) {
			buf_free(b);
			return NULL;
		}
		b->used = true;
		b->w = w;
		b->h = h;
		L.add_listener(b->buf, buf_listener, b);
		return b;
	}
	return NULL;
}

static bool sym(void *h, const char *name, void *to)
{
	*(void **)to = dlsym(h, name);
	return *(void **)to != NULL;
}

bool wls_init(SDL_Window *win, Uint32 wakeev, bool debug, const char **why)
{
	SDL_PropertiesID p = SDL_GetWindowProperties(win);
	W.debug = debug;
	W.dpy = SDL_GetPointerProperty(p, SDL_PROP_WINDOW_WAYLAND_DISPLAY_POINTER, NULL);
	W.parent = SDL_GetPointerProperty(p, SDL_PROP_WINDOW_WAYLAND_SURFACE_POINTER, NULL);
	W.wake = wakeev;
	DBG("display %p, SDL's surface %p\n", (void *)W.dpy, (void *)W.parent);
	*why = "not a Wayland window";
	if (!W.dpy || !W.parent)
		return false;
	void *h = dlopen("libwayland-client.so.0", RTLD_NOW | RTLD_NOLOAD);
	DBG("libwayland-client %s\n", h ? "found" : "not loaded");
	*why = "libwayland-client 1.20 or newer needed";
	if (!h || !sym(h, "wl_proxy_marshal_flags", &L.marshal) || !sym(h, "wl_proxy_add_listener", &L.add_listener) ||
		!sym(h, "wl_proxy_destroy", &L.destroy) || !sym(h, "wl_proxy_get_version", &L.version) ||
		!sym(h, "wl_display_roundtrip", &L.roundtrip) || !sym(h, "wl_display_flush", &L.flush) ||
		!sym(h, "wl_registry_interface", &L.registry) || !sym(h, "wl_compositor_interface", &L.compositor) ||
		!sym(h, "wl_subcompositor_interface", &L.subcompositor) ||
		!sym(h, "wl_subsurface_interface", &L.subsurface) || !sym(h, "wl_surface_interface", &L.surface) ||
		!sym(h, "wl_region_interface", &L.region) || !sym(h, "wl_shm_interface", &L.shm) ||
		!sym(h, "wl_shm_pool_interface", &L.shm_pool) || !sym(h, "wl_buffer_interface", &L.buffer) ||
		!sym(h, "wl_callback_interface", &L.callback))
		return false;
	DBG("libwayland-client symbols found\n");
	vp_types[0] = &vp_viewport_if;
	vp_types[1] = L.surface;
	/* wl_display.get_registry */
	W.registry = L.marshal(P(W.dpy), 1, L.registry, VER(P(W.dpy)), 0, NULL);
	if (!W.registry)
		return false;
	L.add_listener(W.registry, reg_listener, NULL);
	*why = "the compositor lost the connection";
	if (L.roundtrip(W.dpy) < 0)
		goto fail;
	*why = "the compositor has no wl_shm, wl_subcompositor or wp_viewporter, or wl_compositor older than 4";
	if (!W.compositor || W.compositor_v < 4 || !W.subcompositor || !W.shm || !W.viewporter)
		goto fail;
	*why = "cannot make a sub-surface";
	W.surface = NEW(W.compositor, 0, L.surface);
	if (!W.surface)
		goto fail;
	W.sub = NEW(W.subcompositor, 1, L.subsurface, W.surface, P(W.parent));
	W.viewport = NEW(W.viewporter, 1, &vp_viewport_if, W.surface);
	struct wl_proxy *none = NEW(W.compositor, 1, L.region);
	if (!W.sub || !W.viewport || !none) {
		if (none)
			DEL(none, 0);
		goto fail;
	}
	REQ(W.surface, 5, none); /* set_input_region: empty */
	DEL(none, 0);
	DBG("sub-surface %p, viewport %p\n", (void *)W.surface, (void *)W.viewport);
	*why = "no shared memory buffer";
	uint8_t *px;
	size_t len;
	W.pbuf = shm_buffer(1, 1, &px, &len);
	if (!W.pbuf)
		goto fail;
	memset(px, 0, len);
	munmap(px, len);
	*why = "the compositor lost the connection";
	if (L.roundtrip(W.dpy) < 0)
		goto fail;
	DBG("ready\n");
	return true;
fail:
	wls_quit();
	return false;
}

/* Rows of rect r from the last frame's buffer into b. */
static void copy_rect(Buf *b, const SDL_Rect *r)
{
	SDL_Rect c;
	if (!SDL_GetRectIntersection(r, &(SDL_Rect){ 0, 0, b->w, b->h }, &c))
		return;
	for (int y = c.y; y < c.y + c.h; y++)
		memcpy(b->px + ((size_t)y * b->w + c.x) * 4, W.last->px + ((size_t)y * b->w + c.x) * 4, (size_t)c.w * 4);
}

SDL_Surface *wls_begin(int pw, int ph, bool *fresh)
{
	*fresh = false;
	for (int i = 0; i < NBUF * 2; i++) {
		Buf *b = &W.b[i];
		if (b->used && !b->stale && (b->w != pw || b->h != ph)) {
			if (W.last == b)
				W.last = NULL;
			if (W.cur == b)
				W.cur = NULL;
			b->stale = true;
			if (!b->busy)
				buf_free(b);
		}
	}
	if (W.cur)
		return W.cur->s;
	Buf *b = NULL;
	int n = 0;
	for (int i = 0; i < NBUF * 2; i++) {
		Buf *x = &W.b[i];
		if (!x->used || x->stale)
			continue;
		n++;
		if (!x->busy && (!b || x->seq > b->seq))
			b = x;
	}
	if (!b && n < NBUF)
		b = buf_new(pw, ph);
	if (!b) {
		if (n < NBUF && !W.warned)
			fprintf(stderr, "warning: no shared memory buffer of %dx%d · %s\n", pw, ph, strerror(errno));
		W.warned = W.warned || n < NBUF;
		return NULL;
	}
	if (b->seq != W.seq) {
		if (!W.last || W.last == b) {
			*fresh = true;
		} else if (!b->seq || W.seq - b->seq >= HIST) {
			memcpy(b->px, W.last->px, b->len);
		} else {
			for (Uint64 s = b->seq + 1; s <= W.seq; s++)
				for (int i = 0; i < W.hist[s % HIST].n; i++)
					copy_rect(b, &W.hist[s % HIST].r[i]);
		}
		b->seq = W.seq;
	}
	W.cur = b;
	return b->s;
}

void wls_end(const SDL_Rect *r, int n, int lw, int lh)
{
	Buf *b = W.cur;
	if (!b || n <= 0)
		return;
	if (lw != W.lw || lh != W.lh) {
		W.lw = lw;
		W.lh = lh;
		REQ(W.viewport, 2, lw, lh); /* set_destination */
		struct wl_proxy *all = NEW(W.compositor, 1, L.region);
		if (all) {
			REQ(all, 1, 0, 0, lw, lh);
			REQ(W.surface, 4, all); /* set_opaque_region */
			DEL(all, 0);
		}
	}
	REQ(W.surface, 1, b->buf, 0, 0); /* attach */
	W.seq++;
	int k = W.seq % HIST;
	if (n > MAXR) {
		SDL_Rect u = r[0];
		for (int i = 1; i < n; i++)
			SDL_GetRectUnion(&u, &r[i], &u);
		W.hist[k].n = 1;
		W.hist[k].r[0] = u;
	} else {
		W.hist[k].n = n;
		memcpy(W.hist[k].r, r, sizeof(*r) * n);
	}
	for (int i = 0; i < W.hist[k].n; i++) {
		const SDL_Rect *d = &W.hist[k].r[i];
		REQ(W.surface, 9, d->x, d->y, d->w, d->h); /* damage_buffer */
	}
	W.frame = NEW(W.surface, 3, L.callback);
	if (W.frame)
		L.add_listener(W.frame, frame_listener, NULL);
	REQ0(W.surface, 6); /* commit: cached until the parent's */
	if (!W.mapped) {
		W.mapped = true;
		DBG("first frame %dx%d on %dx%d\n", b->w, b->h, lw, lh);
		REQ(P(W.parent), 1, W.pbuf, 0, 0);
		REQ(P(W.parent), 9, 0, 0, 1, 1);
	}
	REQ0(P(W.parent), 6);
	L.flush(W.dpy);
	b->busy = true;
	b->seq = W.seq;
	W.last = b;
	W.cur = NULL;
}

bool wls_ready(void)
{
	if (W.frame)
		return false;
	if (W.cur)
		return true;
	int n = 0;
	for (int i = 0; i < NBUF * 2; i++) {
		if (!W.b[i].used || W.b[i].stale)
			continue;
		n++;
		if (!W.b[i].busy)
			return true;
	}
	return n < NBUF;
}

void wls_quit(void)
{
	if (!L.marshal)
		return;
	if (W.frame)
		L.destroy(W.frame);
	for (int i = 0; i < NBUF * 2; i++)
		if (W.b[i].used)
			buf_free(&W.b[i]);
	if (W.viewport)
		DEL(W.viewport, 0);
	if (W.sub)
		DEL(W.sub, 0);
	if (W.surface)
		DEL(W.surface, 0);
	if (W.pbuf)
		DEL(W.pbuf, 0);
	if (W.viewporter)
		DEL(W.viewporter, 0);
	if (W.subcompositor)
		DEL(W.subcompositor, 0);
	if (W.shm)
		L.destroy(W.shm);
	if (W.compositor)
		L.destroy(W.compositor);
	if (W.registry)
		L.destroy(W.registry);
	if (W.dpy)
		L.flush(W.dpy);
	memset(&W, 0, sizeof(W));
}
