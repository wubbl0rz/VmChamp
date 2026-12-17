// SPDX-License-Identifier: GPL-3.0-or-later
/*
 * vmchamp-gpuview: shows the screen of a vmchamp vm machine with a GPU
 * (setting gpu native), with keyboard and mouse, through QEMU's D-Bus
 * display (-display dbus,p2p=on). vmchamp runs it as
 *
 *   vmchamp-gpuview --fd N --title TEXT
 *
 * fd N is our end of a socketpair whose other end vmchamp already handed
 * to QEMU over QMP (getfd + add_client protocol=@dbus-display). On it we
 * are the D-Bus client (QEMU authenticates as the server); we open a
 * second socketpair for the listener and give it to
 * Console_0.RegisterListener, then QEMU calls us: Scanout/Update (pixels
 * in the message), Listener.Unix.Map (a shared memfd) and
 * Listener.Unix.ScanoutDMABUF2 (the guest GPU buffer as a dmabuf, imported
 * with GdkDmabufTextureBuilder, so the host's Mesa does the work: no copy
 * through the CPU; a buffer without a modifier, as a native context GPU
 * gives, through EGL as a GL texture, see egl_init). Keys and mouse go back as Keyboard/Mouse calls, the
 * window size as Console.SetUIInfo. No QMP, no network, no files of its
 * own; the interface is QEMU's ui/dbus-display1.xml (QEMU 11.1).
 *
 * Exit: 0 when the window is closed (the machine keeps running) or when
 * QEMU closes the connection (the machine stopped; one line on stderr),
 * 2 for bad arguments, 1 for other errors.
 *
 * Why C and GTK 4, not Go: vmchamp is CGO_ENABLED=0 and static; a Go
 * GTK binding needs cgo and is large. The viewer must be dynamic anyway
 * (dmabuf import needs the host's GTK and Mesa), and in C it links only
 * libgtk-4, libgio/gobject/glib and libcairo (one call for a region), all
 * there wherever GTK 4 is. GTK >= 4.14 (GdkDmabufTextureBuilder, the
 * X8 memory formats). Built in tools/release/Dockerfile (stage gpuview),
 * shipped in the viewer bundle; docs/dev/viewer-static.md.
 *
 * --paste ARG (repeated) is the command that sets the guest's clipboard
 * from stdin, run on a paste key (see "paste" below); none: no paste.
 *
 * Debug: --dump-frame FILE writes the frame shown as PNG (after changes,
 * at most every 200 ms), for tests without a screen grabber.
 */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <unistd.h>

#include <gio/gio.h>
#include <gio/gunixfdlist.h>
#include <glib-unix.h>
#include <gtk/gtk.h>

#include "keymap.h"

#define PROG "vmchamp-gpuview"
#define USAGE "  " PROG " --fd N --title TEXT [--paste ARG]...\n"

#define CONSOLE_PATH "/org/qemu/Display1/Console_0"
#define LISTENER_PATH "/org/qemu/Display1/Listener"
#define IF_CONSOLE "org.qemu.Display1.Console"
#define IF_KEYBOARD "org.qemu.Display1.Keyboard"
#define IF_MOUSE "org.qemu.Display1.Mouse"
#define IF_MAP "org.qemu.Display1.Listener.Unix.Map"
#define IF_DMABUF2 "org.qemu.Display1.Listener.Unix.ScanoutDMABUF2"

#define DRM_MOD_INVALID 0x00ffffffffffffffULL
#define DRM_MOD_LINEAR 0ULL
#define MAX_PLANES 4
#define MAX_DIM 16384

/* pixman's format codes (pixman.h: PIXMAN_FORMAT(bpp, type, a, r, g, b)):
 * QEMU sends its surface format. 32-bit words in host (little) endian. */
#define PIXFMT(bpp, type, a, r, g, b) \
	(((bpp) << 24) | ((type) << 16) | ((a) << 12) | ((r) << 8) | ((g) << 4) | (b))
#define PT_ARGB 2
#define PT_ABGR 3
#define PT_BGRA 8
#define PT_RGBA 9
#define PIX_R5G6B5 PIXFMT(16, PT_ARGB, 0, 5, 6, 5)

/* Mouse button values of org.qemu.Display1.Mouse. */
enum { BTN_LEFT, BTN_MIDDLE, BTN_RIGHT, BTN_WHEEL_UP, BTN_WHEEL_DOWN, BTN_SIDE, BTN_EXTRA, BTN_N };

/* A frame source in CPU memory: a heap copy (Scanout/Update) or a shared
 * map (ScanoutMap). Textures hold a reference, so a new scanout never
 * frees memory a texture still shows. */
typedef struct {
	gatomicrefcount ref;
	guint8 *base;
	size_t len;
	gboolean mapped;
} Pixels;

/* The fds of a dmabuf scanout, open while a texture uses them. */
typedef struct {
	gatomicrefcount ref;
	int n;
	int fd[MAX_PLANES];
} Dmabuf;

enum { SRC_NONE, SRC_PIXELS, SRC_DMABUF };

static struct {
	GMainLoop *loop;
	int status;
	GtkWidget *window, *display;
	gboolean shown;
	GDBusConnection *conn, *lconn;
	GDBusNodeInfo *node;

	/* the frame */
	int kind;
	int w, h; /* the scanout (guest) size */
	gboolean flip;
	Pixels *px;
	size_t px_off;
	int px_stride;
	guint32 px_fmt;
	Dmabuf *dmabuf;
	struct GlImage_ *glimg; /* the dmabuf imported implicitly (modifier INVALID) */
	guint32 fourcc, offset[MAX_PLANES], stride[MAX_PLANES];
	int planes, bw, bh, sx, sy;
	guint64 modifier;
	GdkTexture *tex;
	gboolean dirty;
	gboolean disabled; /* black until the next scanout or update */
	gboolean warned;
	GSList *pending; /* UpdateDMABUF calls answered after the paint (Pend) */
	guint pending_timer;
	gboolean answer_at_import; /* default; VMCHAMP_GPUVIEW_ANSWER=paint: after the paint */
	guint64 frame_seq, drawn_seq, counted_seq; /* frames made, drawn, counted */
	guint drop_timer; /* drops the import cache after a lasting Disable */
	guint black_timer; /* shows black after a lasting Disable */

	/* the monitor of the window, its refresh rate as sent to QEMU */
	GdkMonitor *mon;
	gulong mon_handler;
	int refresh_mhz, sent_mhz;

	/* placement of the frame in the widget, from the last snapshot */
	double ox, oy, scale;

	/* the cursor */
	GdkTexture *cursor_tex;
	GdkCursor *cursor, *none;
	int hot_x, hot_y, mouse_x, mouse_y;
	gboolean mouse_on;

	/* input */
	gboolean abs;
	gboolean have_last;
	double last_x, last_y, acc_x, acc_y, acc_scroll;
	guint last_abs_x, last_abs_y;
	guint8 keys[1024 / 8];
	gboolean buttons[BTN_N];

	guint ui_timer;
	guint ui_w, ui_h;
	const char *dump;
	guint dump_timer;
} V = { .status = 0, .last_abs_x = UINT_MAX };

static const char listener_xml[] =
	"<node>"
	"<interface name='org.qemu.Display1.Listener'>"
	"<method name='Scanout'><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='ay' direction='in'/></method>"
	"<method name='Update'><arg type='i' direction='in'/><arg type='i' direction='in'/><arg type='i' direction='in'/><arg type='i' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='ay' direction='in'/></method>"
	"<method name='ScanoutDMABUF'><arg type='h' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='t' direction='in'/><arg type='b' direction='in'/></method>"
	"<method name='UpdateDMABUF'><arg type='i' direction='in'/><arg type='i' direction='in'/><arg type='i' direction='in'/><arg type='i' direction='in'/></method>"
	"<method name='Disable'/>"
	"<method name='MouseSet'><arg type='i' direction='in'/><arg type='i' direction='in'/><arg type='i' direction='in'/></method>"
	"<method name='CursorDefine'><arg type='i' direction='in'/><arg type='i' direction='in'/><arg type='i' direction='in'/><arg type='i' direction='in'/><arg type='ay' direction='in'/></method>"
	"<property name='Interfaces' type='as' access='read'/>"
	"</interface>"
	"<interface name='" IF_MAP "'>"
	"<method name='ScanoutMap'><arg type='h' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/></method>"
	"<method name='UpdateMap'><arg type='i' direction='in'/><arg type='i' direction='in'/><arg type='i' direction='in'/><arg type='i' direction='in'/></method>"
	"</interface>"
	"<interface name='" IF_DMABUF2 "'>"
	"<method name='ScanoutDMABUF2'><arg type='ah' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='au' direction='in'/><arg type='au' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='u' direction='in'/><arg type='t' direction='in'/><arg type='b' direction='in'/></method>"
	"</interface>"
	"</node>";

static void quit(int status)
{
	V.status = status;
	g_main_loop_quit(V.loop);
}

/* ---- frame sources ---- */

static Pixels *pixels_ref(Pixels *p)
{
	g_atomic_ref_count_inc(&p->ref);
	return p;
}

static void pixels_unref(gpointer data)
{
	Pixels *p = data;
	if (!p || !g_atomic_ref_count_dec(&p->ref))
		return;
	if (p->mapped)
		munmap(p->base, p->len);
	else
		g_free(p->base);
	g_free(p);
}

static void dmabuf_unref(gpointer data)
{
	Dmabuf *d = data;
	if (!d || !g_atomic_ref_count_dec(&d->ref))
		return;
	for (int i = 0; i < d->n; i++)
		close(d->fd[i]);
	g_free(d);
}

static void frame_changed(void);

/* ---- implicit dmabufs through EGL ----
 *
 * QEMU sends DRM_FORMAT_MOD_INVALID for the guest scanouts of a native
 * context GPU (virtio-gpu's SET_SCANOUT_BLOB carries no modifier): the
 * layout (tiling) is only in the host kernel's buffer metadata. Only an
 * implicit import reads it: EGL_LINUX_DMA_BUF_EXT without the modifier
 * attributes, as QEMU's own GTK UI does, bound to a GL texture of a GDK GL
 * context (shared with GTK's, so both GTK renderers take it). EGL and GL
 * come from eglGetProcAddress: no link to libEGL, the viewer starts where
 * there is none and falls back to reading the buffer as linear. */

#define EGL_NONE_ 0x3038
#define EGL_HEIGHT_ 0x3056
#define EGL_WIDTH_ 0x3057
#define EGL_EXTENSIONS_ 0x3055
#define EGL_LINUX_DMA_BUF_EXT_ 0x3270
#define EGL_LINUX_DRM_FOURCC_EXT_ 0x3271
#define GL_TEXTURE_2D_ 0x0DE1
#define GL_TEXTURE_MAG_FILTER_ 0x2800
#define GL_TEXTURE_MIN_FILTER_ 0x2801
#define GL_TEXTURE_WRAP_S_ 0x2802
#define GL_TEXTURE_WRAP_T_ 0x2803
#define GL_LINEAR_ 0x2601
#define GL_CLAMP_TO_EDGE_ 0x812F

/* EGL_DMA_BUF_PLANE<i>_FD_EXT, _OFFSET_EXT, _PITCH_EXT */
static const gint32 egl_plane_attr[MAX_PLANES][3] = {
	{ 0x3272, 0x3273, 0x3274 },
	{ 0x3275, 0x3276, 0x3277 },
	{ 0x3278, 0x3279, 0x327A },
	{ 0x3440, 0x3441, 0x3442 },
};

static struct {
	gboolean tried, ok, warned;
	GdkGLContext *ctx;
	void *dpy;
	void *(*GetCurrentDisplay)(void);
	const char *(*QueryString)(void *dpy, gint32 name);
	void *(*CreateImageKHR)(void *dpy, void *ctx, guint32 target, void *buf, const gint32 *attrs);
	guint32 (*DestroyImageKHR)(void *dpy, void *img);
	gint32 (*GetError)(void);
	void (*ImageTargetTexture2DOES)(guint32 target, void *img);
	void (*GenTextures)(int n, guint32 *ids);
	void (*DeleteTextures)(int n, const guint32 *ids);
	void (*BindTexture)(guint32 target, guint32 id);
	void (*TexParameteri)(guint32 target, guint32 name, int value);
	guint32 (*GlGetError)(void);
	void (*Flush)(void);
} E;

/* A dmabuf scanout as a GL texture: every GdkGLTexture of the scanout
 * (one per update) holds a reference; the last one deletes it. */
typedef struct GlImage_ {
	gatomicrefcount ref;
	guint32 tex;
	void *img;
	Dmabuf *d;
} GlImage;

/* The fallback, said once. */
static void egl_warn(const char *why)
{
	if (E.warned)
		return;
	E.warned = TRUE;
	fprintf(stderr, "warning: GPU frames without a modifier are read as linear and may look garbled · %s\n", why);
}

static gboolean egl_init(void)
{
	if (E.tried)
		return E.ok;
	E.tried = TRUE;
	GError *err = NULL;
	void *h = dlopen("libEGL.so.1", RTLD_NOW | RTLD_LOCAL);
	void *(*gpa)(const char *) = h ? (void *(*)(const char *))dlsym(h, "eglGetProcAddress") : NULL;
	if (!gpa) {
		egl_warn("no libEGL.so.1");
		return FALSE;
	}
#define RESOLVE(field, name) (E.field = (__typeof__(E.field))(dlsym(h, name) ? dlsym(h, name) : gpa(name)))
	RESOLVE(GetCurrentDisplay, "eglGetCurrentDisplay");
	RESOLVE(QueryString, "eglQueryString");
	RESOLVE(CreateImageKHR, "eglCreateImageKHR");
	RESOLVE(DestroyImageKHR, "eglDestroyImageKHR");
	RESOLVE(GetError, "eglGetError");
	RESOLVE(ImageTargetTexture2DOES, "glEGLImageTargetTexture2DOES");
	RESOLVE(GenTextures, "glGenTextures");
	RESOLVE(DeleteTextures, "glDeleteTextures");
	RESOLVE(BindTexture, "glBindTexture");
	RESOLVE(TexParameteri, "glTexParameteri");
	RESOLVE(GlGetError, "glGetError");
	RESOLVE(Flush, "glFlush");
#undef RESOLVE
	if (!E.GetCurrentDisplay || !E.QueryString || !E.CreateImageKHR || !E.DestroyImageKHR || !E.GetError ||
		!E.ImageTargetTexture2DOES || !E.GenTextures || !E.DeleteTextures || !E.BindTexture || !E.TexParameteri ||
		!E.GlGetError || !E.Flush) {
		egl_warn("EGL or GL lacks dmabuf import");
		return FALSE;
	}
	E.ctx = gdk_display_create_gl_context(gtk_widget_get_display(V.display), &err);
	if (!E.ctx || !gdk_gl_context_realize(E.ctx, &err)) {
		char *why = g_strdup_printf("no GL in GTK, %s", err ? err->message : "unknown error");
		egl_warn(why);
		g_free(why);
		g_clear_error(&err);
		g_clear_object(&E.ctx);
		return FALSE;
	}
	gdk_gl_context_make_current(E.ctx);
	/* GTK on X11 may use GLX: then there is no current EGL display. */
	E.dpy = E.GetCurrentDisplay();
	const char *ext = E.dpy ? E.QueryString(E.dpy, EGL_EXTENSIONS_) : NULL;
	if (!E.dpy || !ext || !strstr(ext, "EGL_EXT_image_dma_buf_import")) {
		egl_warn(E.dpy ? "EGL lacks EGL_EXT_image_dma_buf_import" : "GTK uses GLX, not EGL");
		gdk_gl_context_clear_current();
		g_clear_object(&E.ctx);
		return FALSE;
	}
	E.ok = TRUE;
	return TRUE;
}

/* Runs from the main loop: GTK may release a texture while it renders
 * with its own GL context current. */
static gboolean gl_image_free(gpointer data)
{
	GlImage *g = data;
	gdk_gl_context_make_current(E.ctx);
	E.DeleteTextures(1, &g->tex);
	E.DestroyImageKHR(E.dpy, g->img);
	dmabuf_unref(g->d);
	g_free(g);
	return G_SOURCE_REMOVE;
}

static void gl_image_unref(gpointer data)
{
	GlImage *g = data;
	if (g && g_atomic_ref_count_dec(&g->ref))
		g_idle_add(gl_image_free, g);
}

/* The current dmabuf scanout imported implicitly, or NULL (after one
 * warning). */
static GlImage *gl_image_new(void)
{
	if (!egl_init())
		return NULL;
	gint32 at[8 + 6 * MAX_PLANES + 1];
	int n = 0;
	at[n++] = EGL_WIDTH_;
	at[n++] = V.bw;
	at[n++] = EGL_HEIGHT_;
	at[n++] = V.bh;
	at[n++] = EGL_LINUX_DRM_FOURCC_EXT_;
	at[n++] = (gint32)V.fourcc;
	for (int i = 0; i < V.planes; i++) {
		at[n++] = egl_plane_attr[i][0];
		at[n++] = V.dmabuf->fd[i < V.dmabuf->n ? i : 0];
		at[n++] = egl_plane_attr[i][1];
		at[n++] = (gint32)V.offset[i];
		at[n++] = egl_plane_attr[i][2];
		at[n++] = (gint32)V.stride[i];
	}
	at[n++] = EGL_NONE_;
	gdk_gl_context_make_current(E.ctx);
	void *img = E.CreateImageKHR(E.dpy, NULL, EGL_LINUX_DMA_BUF_EXT_, NULL, at);
	if (!img) {
		char *why = g_strdup_printf("EGL refused the buffer, error 0x%x", (unsigned)E.GetError());
		egl_warn(why);
		g_free(why);
		return NULL;
	}
	while (E.GlGetError() != 0)
		; /* earlier errors are not ours (GL_NO_ERROR ends the queue) */
	guint32 tex = 0;
	E.GenTextures(1, &tex);
	E.BindTexture(GL_TEXTURE_2D_, tex);
	E.TexParameteri(GL_TEXTURE_2D_, GL_TEXTURE_MIN_FILTER_, GL_LINEAR_);
	E.TexParameteri(GL_TEXTURE_2D_, GL_TEXTURE_MAG_FILTER_, GL_LINEAR_);
	E.TexParameteri(GL_TEXTURE_2D_, GL_TEXTURE_WRAP_S_, GL_CLAMP_TO_EDGE_);
	E.TexParameteri(GL_TEXTURE_2D_, GL_TEXTURE_WRAP_T_, GL_CLAMP_TO_EDGE_);
	E.ImageTargetTexture2DOES(GL_TEXTURE_2D_, img);
	guint32 gerr = E.GlGetError();
	E.BindTexture(GL_TEXTURE_2D_, 0);
	if (gerr) {
		E.DeleteTextures(1, &tex);
		E.DestroyImageKHR(E.dpy, img);
		char *why = g_strdup_printf("GL refused the EGL image, error 0x%x", gerr);
		egl_warn(why);
		g_free(why);
		return NULL;
	}
	/* The texture is made here and used in GTK's contexts. */
	E.Flush();
	g_debug("scanout imported through EGL (implicit modifier)");
	GlImage *g = g_new0(GlImage, 1);
	g_atomic_ref_count_init(&g->ref);
	g->tex = tex;
	g->img = img;
	g_atomic_ref_count_inc(&V.dmabuf->ref);
	g->d = V.dmabuf;
	return g;
}

/* A new texture of the GL image per update: GTK sees the change (a
 * texture is immutable for it) and redraws only the region. */
static GdkTexture *gl_texture(GdkTexture *prev, int x, int y, int w, int h)
{
	GdkGLTextureBuilder *b = gdk_gl_texture_builder_new();
	gdk_gl_texture_builder_set_context(b, E.ctx);
	gdk_gl_texture_builder_set_id(b, V.glimg->tex);
	gdk_gl_texture_builder_set_width(b, V.bw);
	gdk_gl_texture_builder_set_height(b, V.bh);
	if (prev) {
		cairo_rectangle_int_t r = { x, y, w, h };
		cairo_region_t *reg = cairo_region_create_rectangle(&r);
		gdk_gl_texture_builder_set_update_texture(b, prev);
		gdk_gl_texture_builder_set_update_region(b, reg);
		cairo_region_destroy(reg);
	}
	g_atomic_ref_count_inc(&V.glimg->ref);
	GdkTexture *t = gdk_gl_texture_builder_build(b, gl_image_unref, V.glimg);
	g_object_unref(b);
	return t;
}

/* ---- stats (VMCHAMP_GPUVIEW_STATS=1): one line a second on stderr ---- */

static struct {
	gboolean on;
	guint scanouts, updates, painted, imports, hits, timeouts, answers, iv_n, disables, black;
	double imp_sum, imp_max, ans_sum, ans_max, iv_sum, iv_sq, iv_max;
	gint64 last_update;
} S;

static double ms_since(gint64 t0)
{
	return (g_get_monotonic_time() - t0) / 1000.0;
}

static void stat_add(double v, double *sum, double *max)
{
	*sum += v;
	if (v > *max)
		*max = v;
}

/* No libm for one square root. */
static double sqrt_(double v)
{
	double x = v > 1 ? v : 1;
	if (v <= 0)
		return 0;
	for (int i = 0; i < 40; i++)
		x = 0.5 * (x + v / x);
	return x;
}

static gboolean stats_tick(gpointer d)
{
	double iv_avg = S.iv_n ? S.iv_sum / S.iv_n : 0;
	double iv_sd = S.iv_n ? sqrt_(MAX(S.iv_sq / S.iv_n - iv_avg * iv_avg, 0)) : 0;
	fprintf(stderr,
		"stats · scanouts %u · updates %u · painted %u · imports %u avg %.2f max %.2f ms"
		" · answer avg %.2f max %.2f ms · timeouts %u · interval avg %.2f sd %.2f max %.2f ms"
		" · cache hits %u · disables %u · black %u · monitor %.2f Hz\n",
		S.scanouts, S.updates, S.painted, S.imports, S.imports ? S.imp_sum / S.imports : 0, S.imp_max,
		S.answers ? S.ans_sum / S.answers : 0, S.ans_max, S.timeouts, iv_avg, iv_sd, S.iv_max, S.hits,
		S.disables, S.black, V.refresh_mhz / 1000.0);
	gint64 last = S.last_update;
	gboolean on = S.on;
	memset(&S, 0, sizeof(S));
	S.on = on;
	S.last_update = last;
	return G_SOURCE_CONTINUE;
}

/* ---- the import cache ----
 *
 * A guest compositor flips between 2 or 3 buffers, and QEMU sends each
 * flip as a ScanoutDMABUF2 with a new fd of the same buffer: the buffers
 * are known by the inode of their dmabuf (one per buffer while open), so
 * a flip back re-uses the fds and the EGL import of last time. The
 * entries keep their buffers open: at most CACHE_N, dropped on a new size
 * or format, a 2D scanout, a Disable that lasts (QEMU also says Disable
 * between two scanouts) and at exit. */

#define CACHE_N 4

typedef struct {
	dev_t dev[MAX_PLANES];
	ino_t ino[MAX_PLANES];
	int nfds, planes, bw, bh;
	guint32 fourcc, offset[MAX_PLANES], stride[MAX_PLANES];
	guint64 modifier;
} BufKey;

typedef struct {
	BufKey key;
	Dmabuf *d;
	GlImage *g; /* NULL: not imported through EGL */
	guint64 used;
} CacheEntry;

static CacheEntry cache[CACHE_N];
static guint64 cache_clock;

static void cache_drop(CacheEntry *e)
{
	g_clear_pointer(&e->g, gl_image_unref);
	g_clear_pointer(&e->d, dmabuf_unref);
	memset(e, 0, sizeof(*e));
}

static void cache_flush(void)
{
	for (int i = 0; i < CACHE_N; i++)
		if (cache[i].d)
			cache_drop(&cache[i]);
}

static gboolean buf_key(BufKey *k, const int *fds, int nfds, int planes, guint32 fourcc, int bw, int bh,
	const guint32 *off, const guint32 *str, guint64 mod)
{
	memset(k, 0, sizeof(*k)); /* the padding too: compared with memcmp */
	for (int i = 0; i < nfds; i++) {
		struct stat st;
		if (fstat(fds[i], &st) < 0)
			return FALSE;
		k->dev[i] = st.st_dev;
		k->ino[i] = st.st_ino;
	}
	k->nfds = nfds;
	k->planes = planes;
	k->bw = bw;
	k->bh = bh;
	k->fourcc = fourcc;
	memcpy(k->offset, off, sizeof(guint32) * planes);
	memcpy(k->stride, str, sizeof(guint32) * planes);
	k->modifier = mod;
	return TRUE;
}

static CacheEntry *cache_find(const BufKey *k)
{
	for (int i = 0; i < CACHE_N; i++)
		if (cache[i].d && !memcmp(&cache[i].key, k, sizeof(*k)))
			return &cache[i];
	return NULL;
}

static void cache_put(const BufKey *k, Dmabuf *d, GlImage *g)
{
	CacheEntry *e = &cache[0];
	for (int i = 0; i < CACHE_N; i++) {
		/* another size or format: the old buffers are gone */
		if (cache[i].d && (cache[i].key.bw != k->bw || cache[i].key.bh != k->bh ||
			cache[i].key.fourcc != k->fourcc || cache[i].key.modifier != k->modifier))
			cache_drop(&cache[i]);
	}
	for (int i = 0; i < CACHE_N; i++) {
		if (!cache[i].d) {
			e = &cache[i];
			break;
		}
		if (cache[i].used < e->used)
			e = &cache[i];
	}
	if (e->d)
		cache_drop(e);
	e->key = *k;
	g_atomic_ref_count_inc(&d->ref);
	e->d = d;
	if (g)
		g_atomic_ref_count_inc(&g->ref);
	e->g = g;
	e->used = ++cache_clock;
}

static void cancel_drop(void)
{
	if (V.drop_timer) {
		g_source_remove(V.drop_timer);
		V.drop_timer = 0;
	}
}

/* QEMU says Disable also when it lets go of the previous buffer of a
 * page flip, between the new scanout and its update: drawn at once, that
 * is a black frame now and then (user report 2026-12-17). So black only
 * when no frame follows within 100 ms (the guest really switched its
 * screen off or changes mode). */
static gboolean black_timeout(gpointer d)
{
	V.black_timer = 0;
	V.disabled = TRUE;
	frame_changed();
	return G_SOURCE_REMOVE;
}

static void cancel_black(void)
{
	if (V.black_timer) {
		g_source_remove(V.black_timer);
		V.black_timer = 0;
	}
}

static gboolean drop_timeout(gpointer d)
{
	V.drop_timer = 0;
	cache_flush();
	return G_SOURCE_REMOVE;
}

static void clear_frame(void)
{
	g_clear_pointer(&V.px, pixels_unref);
	g_clear_object(&V.tex);
	g_clear_pointer(&V.glimg, gl_image_unref);
	g_clear_pointer(&V.dmabuf, dmabuf_unref);
	V.kind = SRC_NONE;
	V.dirty = FALSE;
	V.disabled = FALSE;
	cancel_black();
}

static gboolean pixman_to_gdk(guint32 fmt, GdkMemoryFormat *out)
{
	switch (fmt) {
	case PIXFMT(32, PT_ARGB, 0, 8, 8, 8): *out = GDK_MEMORY_B8G8R8X8; return TRUE;
	case PIXFMT(32, PT_ARGB, 8, 8, 8, 8): *out = GDK_MEMORY_B8G8R8A8_PREMULTIPLIED; return TRUE;
	case PIXFMT(32, PT_ABGR, 0, 8, 8, 8): *out = GDK_MEMORY_R8G8B8X8; return TRUE;
	case PIXFMT(32, PT_ABGR, 8, 8, 8, 8): *out = GDK_MEMORY_R8G8B8A8_PREMULTIPLIED; return TRUE;
	case PIXFMT(32, PT_BGRA, 0, 8, 8, 8): *out = GDK_MEMORY_X8R8G8B8; return TRUE;
	case PIXFMT(32, PT_BGRA, 8, 8, 8, 8): *out = GDK_MEMORY_A8R8G8B8_PREMULTIPLIED; return TRUE;
	case PIXFMT(32, PT_RGBA, 0, 8, 8, 8): *out = GDK_MEMORY_X8B8G8R8; return TRUE;
	case PIXFMT(32, PT_RGBA, 8, 8, 8, 8): *out = GDK_MEMORY_A8B8G8R8_PREMULTIPLIED; return TRUE;
	case PIXFMT(24, PT_ARGB, 0, 8, 8, 8): *out = GDK_MEMORY_B8G8R8; return TRUE;
	case PIXFMT(24, PT_ABGR, 0, 8, 8, 8): *out = GDK_MEMORY_R8G8B8; return TRUE;
	}
	return FALSE;
}

/* r5g6b5 (16-bit VGA modes) has no GDK format: converted to B8G8R8X8. */
static GBytes *convert_565(const guint8 *src, int w, int h, int stride)
{
	guint8 *dst = g_malloc((size_t)w * h * 4);
	for (int y = 0; y < h; y++) {
		const guint16 *s = (const guint16 *)(src + (size_t)y * stride);
		guint8 *d = dst + (size_t)y * w * 4;
		for (int x = 0; x < w; x++) {
			guint16 v = s[x];
			d[4 * x + 0] = ((v & 0x1f) * 527 + 23) >> 6;
			d[4 * x + 1] = (((v >> 5) & 0x3f) * 259 + 33) >> 6;
			d[4 * x + 2] = (((v >> 11) & 0x1f) * 527 + 23) >> 6;
			d[4 * x + 3] = 0xff;
		}
	}
	return g_bytes_new_take(dst, (size_t)w * h * 4);
}

/* The texture of a CPU frame, built at most once per paint. */
static GdkTexture *pixels_texture(void)
{
	GdkMemoryFormat mf;
	const guint8 *data = V.px->base + V.px_off;
	size_t len = (size_t)V.px_stride * V.h;
	if (V.px_fmt == PIX_R5G6B5) {
		GBytes *b = convert_565(data, V.w, V.h, V.px_stride);
		GdkTexture *t = gdk_memory_texture_new(V.w, V.h, GDK_MEMORY_B8G8R8X8, b, (gsize)V.w * 4);
		g_bytes_unref(b);
		return t;
	}
	if (!pixman_to_gdk(V.px_fmt, &mf)) {
		if (!V.warned)
			fprintf(stderr, "warning: cannot show the frame · pixel format 0x%08x\n", V.px_fmt);
		V.warned = TRUE;
		return NULL;
	}
	GBytes *b = g_bytes_new_with_free_func(data, len, pixels_unref, pixels_ref(V.px));
	GdkTexture *t = gdk_memory_texture_new(V.w, V.h, mf, b, V.px_stride);
	g_bytes_unref(b);
	return t;
}

/* A texture of the dmabuf, for the region (x, y, w, h) changed since the
 * previous one (an update), or all of it (prev NULL). */
static GdkTexture *dmabuf_texture(GdkTexture *prev, int x, int y, int w, int h)
{
	GError *err = NULL;
	GdkDmabufTextureBuilder *b = gdk_dmabuf_texture_builder_new();
	gdk_dmabuf_texture_builder_set_display(b, gtk_widget_get_display(V.display));
	gdk_dmabuf_texture_builder_set_width(b, V.bw);
	gdk_dmabuf_texture_builder_set_height(b, V.bh);
	gdk_dmabuf_texture_builder_set_fourcc(b, V.fourcc);
	/* INVALID is "implicit", here only when EGL cannot import it: read
	 * as linear (right for QEMU's udmabuf and dumb buffers). */
	gdk_dmabuf_texture_builder_set_modifier(b, V.modifier == DRM_MOD_INVALID ? DRM_MOD_LINEAR : V.modifier);
	gdk_dmabuf_texture_builder_set_premultiplied(b, TRUE);
	gdk_dmabuf_texture_builder_set_n_planes(b, V.planes);
	for (int i = 0; i < V.planes; i++) {
		gdk_dmabuf_texture_builder_set_fd(b, i, V.dmabuf->fd[i < V.dmabuf->n ? i : 0]);
		gdk_dmabuf_texture_builder_set_offset(b, i, V.offset[i]);
		gdk_dmabuf_texture_builder_set_stride(b, i, V.stride[i]);
	}
	if (prev) {
		cairo_rectangle_int_t r = { x, y, w, h };
		cairo_region_t *reg = cairo_region_create_rectangle(&r);
		gdk_dmabuf_texture_builder_set_update_texture(b, prev);
		gdk_dmabuf_texture_builder_set_update_region(b, reg);
		cairo_region_destroy(reg);
	}
	g_atomic_ref_count_inc(&V.dmabuf->ref);
	GdkTexture *t = gdk_dmabuf_texture_builder_build(b, dmabuf_unref, V.dmabuf, &err);
	g_object_unref(b);
	if (!t) {
		dmabuf_unref(V.dmabuf);
		if (!V.warned) {
			char fcc[5] = { V.fourcc, V.fourcc >> 8, V.fourcc >> 16, V.fourcc >> 24, 0 };
			fprintf(stderr, "warning: cannot show the GPU frame · %s (%s, modifier 0x%016llx)\n",
				err ? err->message : "unknown error", fcc, (unsigned long long)V.modifier);
		}
		V.warned = TRUE;
		g_clear_error(&err);
	}
	return t;
}

/* The texture of the dmabuf scanout, the region (x, y, w, h) changed
 * since prev, or all of it (prev NULL). */
static GdkTexture *scanout_texture(GdkTexture *prev, int x, int y, int w, int h)
{
	if (V.glimg)
		return gl_texture(prev, x, y, w, h);
	return dmabuf_texture(prev, x, y, w, h);
}

static GdkTexture *current_texture(void)
{
	if (V.dirty && V.kind == SRC_PIXELS) {
		g_clear_object(&V.tex);
		V.tex = pixels_texture();
		V.dirty = FALSE;
	}
	return V.tex;
}

/* ---- the display widget ---- */

#define GV_TYPE_DISPLAY (gv_display_get_type())
G_DECLARE_FINAL_TYPE(GvDisplay, gv_display, GV, DISPLAY, GtkWidget)
struct _GvDisplay {
	GtkWidget parent;
};
G_DEFINE_FINAL_TYPE(GvDisplay, gv_display, GTK_TYPE_WIDGET)

static void gv_display_snapshot(GtkWidget *w, GtkSnapshot *s)
{
	int ww = gtk_widget_get_width(w), wh = gtk_widget_get_height(w);
	GdkRGBA black = { 0, 0, 0, 1 };
	gtk_snapshot_append_color(s, &black, &GRAPHENE_RECT_INIT(0, 0, ww, wh));
	GdkTexture *t = V.disabled ? NULL : current_texture();
	V.drawn_seq = V.frame_seq;
	if (!t && V.kind != SRC_NONE)
		S.black++;
	if (!t || V.w <= 0 || V.h <= 0 || ww <= 0 || wh <= 0)
		return;
	double sc = MIN((double)ww / V.w, (double)wh / V.h);
	double dw = V.w * sc, dh = V.h * sc;
	double ox = (ww - dw) / 2, oy = (wh - dh) / 2;
	V.scale = sc;
	V.ox = ox;
	V.oy = oy;
	int fac = gtk_widget_get_scale_factor(w);
	GskScalingFilter f = sc * fac == 1.0 ? GSK_SCALING_FILTER_NEAREST : GSK_SCALING_FILTER_LINEAR;
	gtk_snapshot_push_clip(s, &GRAPHENE_RECT_INIT(ox, oy, dw, dh));
	if (V.flip) { /* y -> 2 oy + dh - y */
		gtk_snapshot_save(s);
		gtk_snapshot_translate(s, &GRAPHENE_POINT_INIT(0, 2 * oy + dh));
		gtk_snapshot_scale(s, 1, -1);
	}
	/* The scanout is (sx, sy, w, h) of a texture that may be larger. */
	graphene_rect_t r = GRAPHENE_RECT_INIT(ox - V.sx * sc, oy - V.sy * sc,
		gdk_texture_get_width(t) * sc, gdk_texture_get_height(t) * sc);
	gtk_snapshot_append_scaled_texture(s, t, f, &r);
	if (V.flip)
		gtk_snapshot_restore(s);
	/* A relative mouse: the guest pointer drawn here (MouseSet). */
	if (!V.abs && V.mouse_on && V.cursor_tex) {
		graphene_rect_t c = GRAPHENE_RECT_INIT(ox + (V.mouse_x - V.hot_x) * sc, oy + (V.mouse_y - V.hot_y) * sc,
			gdk_texture_get_width(V.cursor_tex) * sc, gdk_texture_get_height(V.cursor_tex) * sc);
		gtk_snapshot_append_texture(s, V.cursor_tex, &c);
	}
	gtk_snapshot_pop(s);
}

static void gv_display_measure(GtkWidget *w, GtkOrientation o, int for_size, int *min, int *nat, int *min_base, int *nat_base)
{
	*min = 64;
	if (o == GTK_ORIENTATION_HORIZONTAL)
		*nat = V.w > 0 ? V.w : 1024;
	else
		*nat = V.h > 0 ? V.h : 768;
}

static void schedule_ui_info(void);
static void send_refresh(void);

static void gv_display_size_allocate(GtkWidget *w, int width, int height, int baseline)
{
	schedule_ui_info();
}

static void gv_display_class_init(GvDisplayClass *c)
{
	GtkWidgetClass *wc = GTK_WIDGET_CLASS(c);
	wc->snapshot = gv_display_snapshot;
	wc->measure = gv_display_measure;
	wc->size_allocate = gv_display_size_allocate;
}

static void gv_display_init(GvDisplay *d)
{
	gtk_widget_set_focusable(GTK_WIDGET(d), TRUE);
	gtk_widget_set_hexpand(GTK_WIDGET(d), TRUE);
	gtk_widget_set_vexpand(GTK_WIDGET(d), TRUE);
}

/* ---- calls to QEMU ---- */

static void call(const char *iface, const char *method, GVariant *args)
{
	if (!V.conn || g_dbus_connection_is_closed(V.conn)) {
		if (args)
			g_variant_unref(g_variant_ref_sink(args));
		return;
	}
	/* No callback: sent with NO_REPLY_EXPECTED, in order. */
	g_dbus_connection_call(V.conn, NULL, CONSOLE_PATH, iface, method, args, NULL,
		G_DBUS_CALL_FLAGS_NONE, -1, NULL, NULL, NULL);
}

static gboolean send_ui_info(gpointer data)
{
	V.ui_timer = 0;
	send_refresh();
	GtkWidget *w = V.display;
	GtkNative *n = gtk_widget_get_native(w);
	GdkSurface *surf = n ? gtk_native_get_surface(n) : NULL;
	int lw = gtk_widget_get_width(w), lh = gtk_widget_get_height(w);
	if (!surf || lw <= 0 || lh <= 0)
		return G_SOURCE_REMOVE;
	double fac = gdk_surface_get_scale(surf);
	guint pw = (guint)(lw * fac + 0.5), ph = (guint)(lh * fac + 0.5);
	if (pw == V.ui_w && ph == V.ui_h)
		return G_SOURCE_REMOVE;
	/* A window opened at the guest size asks for nothing (it would make
	 * a boot console's 640x480 the guest's preferred mode). */
	if (!V.ui_w && pw == (guint)V.w && ph == (guint)V.h) {
		V.ui_w = pw;
		V.ui_h = ph;
		return G_SOURCE_REMOVE;
	}
	V.ui_w = pw;
	V.ui_h = ph;
	/* Millimetres from the monitor's size, else 96 dpi. */
	double mmw = lw * 25.4 / 96, mmh = lh * 25.4 / 96;
	GdkMonitor *mon = gdk_display_get_monitor_at_surface(gtk_widget_get_display(w), surf);
	if (mon) {
		GdkRectangle g;
		gdk_monitor_get_geometry(mon, &g);
		int wmm = gdk_monitor_get_width_mm(mon), hmm = gdk_monitor_get_height_mm(mon);
		if (wmm > 0 && hmm > 0 && g.width > 0 && g.height > 0) {
			mmw = (double)lw * wmm / g.width;
			mmh = (double)lh * hmm / g.height;
		}
	}
	call(IF_CONSOLE, "SetUIInfo", g_variant_new("(qqiiuu)", (guint16)MIN(mmw + 0.5, 65535),
		(guint16)MIN(mmh + 0.5, 65535), 0, 0, pw, ph));
	return G_SOURCE_REMOVE;
}

/* The guest adapts its resolution to the window, once the size settles. */
static void schedule_ui_info(void)
{
	if (V.ui_timer)
		g_source_remove(V.ui_timer);
	V.ui_timer = g_timeout_add(300, send_ui_info, NULL);
}

static void release_all(void)
{
	for (guint k = 0; k < sizeof(V.keys) * 8; k++) {
		if (V.keys[k / 8] & (1 << (k % 8))) {
			V.keys[k / 8] &= ~(1 << (k % 8));
			call(IF_KEYBOARD, "Release", g_variant_new("(u)", k));
		}
	}
	for (guint b = 0; b < BTN_N; b++) {
		if (V.buttons[b]) {
			V.buttons[b] = FALSE;
			call(IF_MOUSE, "Release", g_variant_new("(u)", b));
		}
	}
}

/* ---- keyboard ---- */

/* GDK's hardware keycode is the X11/xkb one: evdev + 8. */
static void key(guint keycode, gboolean down)
{
	if (keycode < 8 || keycode - 8 >= qnum_from_linux_len)
		return;
	guint q = qnum_from_linux[keycode - 8];
	if (!q || q >= sizeof(V.keys) * 8)
		return;
	gboolean was = (V.keys[q / 8] >> (q % 8)) & 1;
	if (!down && !was)
		return;
	if (down)
		V.keys[q / 8] |= 1 << (q % 8);
	else
		V.keys[q / 8] &= ~(1 << (q % 8));
	call(IF_KEYBOARD, down ? "Press" : "Release", g_variant_new("(u)", q));
}

/* ---- paste: the host's clipboard into the guest ----
 *
 * Only on a paste key (Ctrl+V, Ctrl+Shift+V, Shift+Insert) in this
 * window, which has the keyboard then: the host's clipboard text goes to
 * the guest's clipboard first (the --paste command, vmchamp's: over ssh
 * into Plasma's Klipper; no --paste with clipboard=no), then the key.
 * Nothing goes in the background. Keys typed meanwhile wait, in order.
 * The same text again is not sent again: what the guest copied itself
 * in between then stays its paste. */

#define PASTE_MAX (1 << 20) /* bytes; vmchamp's helper refuses more too */
#define PASTE_WAIT 5000     /* ms: then the key goes on without the text */

static char **paste_argv;   /* NULL: no paste from the host */
static char *paste_last;    /* the text the guest got last */
static guint paste_gen;     /* the paste in flight; 0 none */
static guint paste_timer;
static struct {
	guint keycode;
	gboolean down;
} paste_q[64];
static int paste_n;

static gboolean is_paste_key(guint keyval, GdkModifierType st)
{
	st &= GDK_CONTROL_MASK | GDK_SHIFT_MASK | GDK_ALT_MASK | GDK_SUPER_MASK | GDK_META_MASK;
	if ((keyval == GDK_KEY_v || keyval == GDK_KEY_V) &&
		(st == GDK_CONTROL_MASK || st == (GDK_CONTROL_MASK | GDK_SHIFT_MASK)))
		return TRUE;
	return (keyval == GDK_KEY_Insert || keyval == GDK_KEY_KP_Insert) && st == GDK_SHIFT_MASK;
}

/* The waiting keys go to the guest; the paste in flight is over. */
static void paste_flush(void)
{
	paste_gen = 0;
	if (paste_timer) {
		g_source_remove(paste_timer);
		paste_timer = 0;
	}
	for (int i = 0; i < paste_n; i++)
		key(paste_q[i].keycode, paste_q[i].down);
	paste_n = 0;
}

static void paste_queue(guint keycode, gboolean down)
{
	if (paste_n == G_N_ELEMENTS(paste_q))
		paste_flush();
	paste_q[paste_n].keycode = keycode;
	paste_q[paste_n].down = down;
	paste_n++;
}

static gboolean paste_timeout(gpointer d)
{
	paste_timer = 0;
	fprintf(stderr, "warning: paste: the guest's clipboard took longer than %d ms, the key goes on\n", PASTE_WAIT);
	paste_flush();
	return G_SOURCE_REMOVE;
}

typedef struct {
	guint gen;
	char *text;
} PasteJob;

static void paste_sent(GObject *o, GAsyncResult *res, gpointer d)
{
	PasteJob *j = d;
	GError *err = NULL;
	char *err_out = NULL;
	GSubprocess *sp = G_SUBPROCESS(o);
	if (!g_subprocess_communicate_utf8_finish(sp, res, NULL, &err_out, &err)) {
		fprintf(stderr, "warning: paste: %s\n", err->message);
		g_error_free(err);
	} else if (!g_subprocess_get_successful(sp)) {
		fprintf(stderr, "warning: paste: the guest's clipboard was not set: %s\n", err_out ? g_strstrip(err_out) : "");
	} else {
		g_free(paste_last);
		paste_last = j->text;
		j->text = NULL;
	}
	if (j->gen == paste_gen)
		paste_flush();
	g_free(err_out);
	g_free(j->text);
	g_free(j);
	g_object_unref(sp);
}

static void paste_got_text(GObject *o, GAsyncResult *res, gpointer d)
{
	guint gen = GPOINTER_TO_UINT(d);
	char *text = gdk_clipboard_read_text_finish(GDK_CLIPBOARD(o), res, NULL);
	if (gen != paste_gen) {
		g_free(text);
		return;
	}
	/* No text (an image, nothing): the guest pastes what it has. */
	if (!text || !*text || (paste_last && g_str_equal(text, paste_last))) {
		g_free(text);
		paste_flush();
		return;
	}
	if (strlen(text) > PASTE_MAX) {
		fprintf(stderr, "warning: paste: the clipboard has %zu bytes, at most %d go into the guest\n", strlen(text), PASTE_MAX);
		g_free(text);
		paste_flush();
		return;
	}
	GError *err = NULL;
	GSubprocess *sp = g_subprocess_newv((const char *const *)paste_argv,
		G_SUBPROCESS_FLAGS_STDIN_PIPE | G_SUBPROCESS_FLAGS_STDOUT_SILENCE | G_SUBPROCESS_FLAGS_STDERR_PIPE, &err);
	if (!sp) {
		fprintf(stderr, "warning: paste: %s\n", err->message);
		g_error_free(err);
		g_free(text);
		paste_flush();
		return;
	}
	PasteJob *j = g_new0(PasteJob, 1);
	j->gen = gen;
	j->text = text;
	g_subprocess_communicate_utf8_async(sp, text, NULL, paste_sent, j);
}

static void paste_start(void)
{
	static guint gens;
	paste_gen = ++gens ? gens : ++gens;
	paste_timer = g_timeout_add(PASTE_WAIT, paste_timeout, NULL);
	gdk_clipboard_read_text_async(gtk_widget_get_clipboard(V.display), NULL, paste_got_text,
		GUINT_TO_POINTER(paste_gen));
}

static gboolean on_key_pressed(GtkEventControllerKey *c, guint keyval, guint keycode, GdkModifierType st, gpointer d)
{
	if (paste_gen) {
		paste_queue(keycode, TRUE);
		return TRUE;
	}
	if (paste_argv && is_paste_key(keyval, st)) {
		paste_queue(keycode, TRUE);
		paste_start();
		return TRUE;
	}
	key(keycode, TRUE);
	return TRUE;
}

static void on_key_released(GtkEventControllerKey *c, guint keyval, guint keycode, GdkModifierType st, gpointer d)
{
	if (paste_gen) {
		paste_queue(keycode, FALSE);
		return;
	}
	key(keycode, FALSE);
}

static void on_active(GObject *o, GParamSpec *p, gpointer d)
{
	if (!gtk_window_is_active(GTK_WINDOW(V.window))) {
		paste_flush();
		release_all();
	}
}

/* ---- mouse ---- */

static void button(guint b, gboolean down)
{
	if (b >= BTN_N || V.buttons[b] == down)
		return;
	V.buttons[b] = down;
	call(IF_MOUSE, down ? "Press" : "Release", g_variant_new("(u)", b));
}

static void wheel(guint b)
{
	call(IF_MOUSE, "Press", g_variant_new("(u)", b));
	call(IF_MOUSE, "Release", g_variant_new("(u)", b));
}

static void on_motion(GtkEventControllerMotion *c, double x, double y, gpointer d)
{
	if (V.w <= 0 || V.h <= 0 || V.scale <= 0)
		return;
	if (V.abs) {
		double gx = (x - V.ox) / V.scale, gy = (y - V.oy) / V.scale;
		guint ux = (guint)CLAMP(gx, 0, V.w - 1), uy = (guint)CLAMP(gy, 0, V.h - 1);
		if (ux == V.last_abs_x && uy == V.last_abs_y)
			return;
		V.last_abs_x = ux;
		V.last_abs_y = uy;
		call(IF_MOUSE, "SetAbsPosition", g_variant_new("(uu)", ux, uy));
		return;
	}
	/* Relative: the motion in guest pixels. GTK 4 cannot lock the host
	 * pointer, so this works only while the pointer is in the window. */
	if (V.have_last) {
		V.acc_x += (x - V.last_x) / V.scale;
		V.acc_y += (y - V.last_y) / V.scale;
		int dx = (int)V.acc_x, dy = (int)V.acc_y;
		if (dx || dy) {
			V.acc_x -= dx;
			V.acc_y -= dy;
			call(IF_MOUSE, "RelMotion", g_variant_new("(ii)", dx, dy));
		}
	}
	V.have_last = TRUE;
	V.last_x = x;
	V.last_y = y;
}

static void on_leave(GtkEventControllerMotion *c, gpointer d)
{
	V.have_last = FALSE;
}

/* Buttons and the wheel (no coordinates needed): legacy events, so a
 * second button while one is held is seen too. */
static gboolean on_event(GtkEventControllerLegacy *c, GdkEvent *e, gpointer d)
{
	switch (gdk_event_get_event_type(e)) {
	case GDK_BUTTON_PRESS:
	case GDK_BUTTON_RELEASE: {
		gboolean down = gdk_event_get_event_type(e) == GDK_BUTTON_PRESS;
		switch (gdk_button_event_get_button(e)) {
		case 1: button(BTN_LEFT, down); break;
		case 2: button(BTN_MIDDLE, down); break;
		case 3: button(BTN_RIGHT, down); break;
		case 8: button(BTN_SIDE, down); break;
		case 9: button(BTN_EXTRA, down); break;
		}
		if (down)
			gtk_widget_grab_focus(V.display);
		return TRUE;
	}
	case GDK_SCROLL:
		switch (gdk_scroll_event_get_direction(e)) {
		case GDK_SCROLL_UP: wheel(BTN_WHEEL_UP); break;
		case GDK_SCROLL_DOWN: wheel(BTN_WHEEL_DOWN); break;
		case GDK_SCROLL_SMOOTH: {
			double dx, dy;
			gdk_scroll_event_get_deltas(e, &dx, &dy);
			V.acc_scroll += dy;
			for (; V.acc_scroll <= -1; V.acc_scroll += 1)
				wheel(BTN_WHEEL_UP);
			for (; V.acc_scroll >= 1; V.acc_scroll -= 1)
				wheel(BTN_WHEEL_DOWN);
			break;
		}
		default: break;
		}
		return TRUE;
	default:
		return FALSE;
	}
}

static void apply_cursor(void)
{
	if (!V.display)
		return;
	if (!V.abs)
		gtk_widget_set_cursor(V.display, NULL);
	else if (!V.mouse_on)
		gtk_widget_set_cursor(V.display, V.none);
	else
		gtk_widget_set_cursor(V.display, V.cursor);
}

static void set_abs(gboolean abs)
{
	V.abs = abs;
	V.have_last = FALSE;
	V.last_abs_x = UINT_MAX;
	apply_cursor();
	gtk_widget_queue_draw(V.display);
}

static void on_abs(GObject *src, GAsyncResult *res, gpointer d)
{
	GVariant *r = g_dbus_connection_call_finish(G_DBUS_CONNECTION(src), res, NULL);
	if (!r)
		return;
	GVariant *v;
	g_variant_get(r, "(v)", &v);
	if (g_variant_is_of_type(v, G_VARIANT_TYPE_BOOLEAN))
		set_abs(g_variant_get_boolean(v));
	g_variant_unref(v);
	g_variant_unref(r);
}

static void on_props_changed(GDBusConnection *c, const char *sender, const char *path, const char *iface,
	const char *signal, GVariant *params, gpointer d)
{
	const char *in;
	GVariant *changed;
	gboolean abs;
	g_variant_get(params, "(&s@a{sv}@as)", &in, &changed, NULL);
	if (g_str_equal(in, IF_MOUSE) && g_variant_lookup(changed, "IsAbsolute", "b", &abs))
		set_abs(abs);
	g_variant_unref(changed);
}

/* ---- the listener: QEMU's calls ---- */

static void frame_changed(void);

static void show_window(void);

static void set_pixels(Pixels *p, size_t off, int w, int h, int stride, guint32 fmt)
{
	clear_frame();
	cancel_drop();
	cache_flush();
	V.kind = SRC_PIXELS;
	V.px = p;
	V.px_off = off;
	V.w = w;
	V.h = h;
	V.px_stride = stride;
	V.px_fmt = fmt;
	V.sx = V.sy = 0;
	V.flip = FALSE;
	V.dirty = TRUE;
	V.warned = FALSE;
	frame_changed();
	show_window();
}

static gboolean bad_size(int w, int h, gsize stride, guint32 fmt)
{
	return w <= 0 || h <= 0 || w > MAX_DIM || h > MAX_DIM || stride < (gsize)w * ((fmt >> 24) / 8) ||
		stride > (gsize)MAX_DIM * 16;
}

static int take_fd(GDBusMethodInvocation *inv, gint32 idx)
{
	GUnixFDList *l = g_dbus_message_get_unix_fd_list(g_dbus_method_invocation_get_message(inv));
	if (!l || idx < 0 || idx >= g_unix_fd_list_get_length(l))
		return -1;
	return g_unix_fd_list_get(l, idx, NULL); /* a dup, ours to close */
}

/* An UpdateDMABUF waiting for its answer. */
typedef struct {
	GDBusMethodInvocation *inv;
	gint64 t;
} Pend;

static void answer(gpointer data)
{
	Pend *p = data;
	S.answers++;
	stat_add(ms_since(p->t), &S.ans_sum, &S.ans_max);
	g_dbus_method_invocation_return_value(p->inv, NULL);
	g_free(p);
}

static void answer_pending(void)
{
	g_slist_free_full(g_steal_pointer(&V.pending), answer);
	if (V.pending_timer) {
		g_source_remove(V.pending_timer);
		V.pending_timer = 0;
	}
}

static gboolean pending_timeout(gpointer d)
{
	V.pending_timer = 0;
	if (V.pending)
		S.timeouts++;
	answer_pending();
	return G_SOURCE_REMOVE;
}

static void scanout_dmabuf(int *fds, int nfds, int x, int y, int w, int h, const guint32 *off, const guint32 *str,
	int planes, guint32 fourcc, int bw, int bh, guint64 mod, gboolean y0_top)
{
	clear_frame();
	cancel_drop();
	S.scanouts++;
	BufKey key;
	gboolean keyed = buf_key(&key, fds, nfds, planes, fourcc, bw, bh, off, str, mod);
	CacheEntry *hit = keyed ? cache_find(&key) : NULL;
	if (hit) {
		for (int i = 0; i < nfds; i++)
			close(fds[i]); /* the same buffer: the cached fds are open */
		g_atomic_ref_count_inc(&hit->d->ref);
		V.dmabuf = hit->d;
		if (hit->g) {
			g_atomic_ref_count_inc(&hit->g->ref);
			V.glimg = hit->g;
		}
		hit->used = ++cache_clock;
		S.hits++;
	} else {
		Dmabuf *d = g_new0(Dmabuf, 1);
		g_atomic_ref_count_init(&d->ref);
		d->n = nfds;
		memcpy(d->fd, fds, sizeof(int) * nfds);
		V.dmabuf = d;
	}
	V.kind = SRC_DMABUF;
	V.planes = planes;
	memcpy(V.offset, off, sizeof(guint32) * planes);
	memcpy(V.stride, str, sizeof(guint32) * planes);
	V.fourcc = fourcc;
	V.modifier = mod;
	V.bw = bw;
	V.bh = bh;
	V.sx = x;
	V.sy = y;
	V.w = w;
	V.h = h;
	/* QEMU's y0_top is in GL terms (QEMU's GTK UI flips when it is
	 * false): false is an ordinary top-down buffer, as virtio-gpu's. */
	V.flip = y0_top;
	V.warned = FALSE;
	/* An explicit modifier goes to GTK as a dmabuf; INVALID (the layout
	 * is in the kernel's buffer metadata) only EGL can import. */
	gint64 t0 = g_get_monotonic_time();
	if (!hit && mod == DRM_MOD_INVALID)
		V.glimg = gl_image_new();
	V.tex = scanout_texture(NULL, 0, 0, 0, 0);
	if (!hit) {
		S.imports++;
		stat_add(ms_since(t0), &S.imp_sum, &S.imp_max);
		if (keyed)
			cache_put(&key, V.dmabuf, V.glimg);
	}
	frame_changed();
	show_window();
}

static void on_listener_call(GDBusConnection *c, const char *sender, const char *path, const char *iface,
	const char *m, GVariant *p, GDBusMethodInvocation *inv, gpointer data)
{
	g_debug("%s", m); /* G_MESSAGES_DEBUG=all shows QEMU's calls */
	if (g_str_equal(m, "Scanout")) {
		guint32 w, h, stride, fmt;
		GVariant *a;
		gsize n;
		g_variant_get(p, "(uuuu@ay)", &w, &h, &stride, &fmt, &a);
		const guint8 *src = g_variant_get_fixed_array(a, &n, 1);
		if (!bad_size(w, h, stride, fmt) && n >= (gsize)stride * h) {
			Pixels *px = g_new0(Pixels, 1);
			g_atomic_ref_count_init(&px->ref);
			px->len = (size_t)stride * h;
			px->base = g_memdup2(src, px->len);
			set_pixels(px, 0, w, h, stride, fmt);
		}
		g_variant_unref(a);
	} else if (g_str_equal(m, "Update")) {
		gint32 x, y, w, h;
		guint32 stride, fmt;
		GVariant *a;
		gsize n;
		g_variant_get(p, "(iiiiuu@ay)", &x, &y, &w, &h, &stride, &fmt, &a);
		const guint8 *src = g_variant_get_fixed_array(a, &n, 1);
		int bpp = (fmt >> 24) / 8;
		if (V.kind == SRC_PIXELS && !V.px->mapped && fmt == V.px_fmt && x >= 0 && y >= 0 && w > 0 && h > 0 &&
			x + w <= V.w && y + h <= V.h && stride >= (guint32)w * bpp && n >= (gsize)stride * (h - 1) + (gsize)w * bpp) {
			for (int r = 0; r < h; r++)
				memcpy(V.px->base + (size_t)(y + r) * V.px_stride + (size_t)x * bpp, src + (size_t)r * stride,
					(size_t)w * bpp);
			V.dirty = TRUE;
			V.disabled = FALSE;
			cancel_black();
			frame_changed();
		}
		g_variant_unref(a);
	} else if (g_str_equal(m, "ScanoutMap")) {
		gint32 idx;
		guint32 off, w, h, stride, fmt;
		g_variant_get(p, "(huuuuu)", &idx, &off, &w, &h, &stride, &fmt);
		int fd = take_fd(inv, idx);
		if (fd >= 0 && !bad_size(w, h, stride, fmt)) {
			size_t len = (size_t)off + (size_t)stride * h;
			void *base = mmap(NULL, len, PROT_READ, MAP_SHARED, fd, 0);
			if (base != MAP_FAILED) {
				Pixels *px = g_new0(Pixels, 1);
				g_atomic_ref_count_init(&px->ref);
				px->base = base;
				px->len = len;
				px->mapped = TRUE;
				set_pixels(px, off, w, h, stride, fmt);
			} else {
				fprintf(stderr, "warning: cannot map the frame · %s\n", g_strerror(errno));
			}
		}
		if (fd >= 0)
			close(fd);
	} else if (g_str_equal(m, "UpdateMap")) {
		if (V.kind == SRC_PIXELS) {
			V.dirty = TRUE;
			V.disabled = FALSE;
			cancel_black();
			frame_changed();
		}
	} else if (g_str_equal(m, "ScanoutDMABUF")) {
		gint32 idx;
		guint32 w, h, stride, fourcc;
		guint64 mod;
		gboolean top;
		g_variant_get(p, "(huuuutb)", &idx, &w, &h, &stride, &fourcc, &mod, &top);
		int fd = take_fd(inv, idx);
		guint32 off = 0;
		if (fd >= 0 && w > 0 && h > 0 && w <= MAX_DIM && h <= MAX_DIM)
			scanout_dmabuf(&fd, 1, 0, 0, w, h, &off, &stride, 1, fourcc, w, h, mod, top);
		else if (fd >= 0)
			close(fd);
	} else if (g_str_equal(m, "ScanoutDMABUF2")) {
		GVariant *fdv, *offv, *strv;
		guint32 x, y, w, h, planes, fourcc, bw, bh;
		guint64 mod;
		gboolean top;
		g_variant_get(p, "(@ahuuuu@au@auuuuutb)", &fdv, &x, &y, &w, &h, &offv, &strv, &planes, &fourcc, &bw, &bh,
			&mod, &top);
		gsize nfd, noff, nstr;
		const gint32 *fdi = g_variant_get_fixed_array(fdv, &nfd, sizeof(gint32));
		const guint32 *offs = g_variant_get_fixed_array(offv, &noff, sizeof(guint32));
		const guint32 *strs = g_variant_get_fixed_array(strv, &nstr, sizeof(guint32));
		int fds[MAX_PLANES], got = 0;
		for (gsize i = 0; i < nfd && i < MAX_PLANES; i++) {
			int fd = take_fd(inv, fdi[i]);
			if (fd < 0)
				break;
			fds[got++] = fd;
		}
		if (got > 0 && got == (int)MIN(nfd, MAX_PLANES) && planes >= 1 && planes <= MAX_PLANES && noff >= planes &&
			nstr >= planes && w > 0 && h > 0 && bw >= x + w && bh >= y + h && bw <= MAX_DIM && bh <= MAX_DIM)
			scanout_dmabuf(fds, got, x, y, w, h, offs, strs, planes, fourcc, bw, bh, mod, top);
		else
			for (int i = 0; i < got; i++)
				close(fds[i]);
		g_variant_unref(fdv);
		g_variant_unref(offv);
		g_variant_unref(strv);
	} else if (g_str_equal(m, "UpdateDMABUF")) {
		gint32 x, y, w, h;
		g_variant_get(p, "(iiii)", &x, &y, &w, &h);
		gint64 now = g_get_monotonic_time();
		S.updates++;
		if (S.last_update) {
			double iv = (now - S.last_update) / 1000.0;
			S.iv_n++;
			S.iv_sq += iv * iv;
			stat_add(iv, &S.iv_sum, &S.iv_max);
		}
		S.last_update = now;
		if (V.kind == SRC_DMABUF) {
			cancel_drop();
			GdkTexture *t = scanout_texture(V.tex, x, y, w, h);
			if (t) {
				g_clear_object(&V.tex);
				V.tex = t;
			}
			V.disabled = FALSE;
			cancel_black();
			frame_changed();
			/* QEMU holds the guest until this answer. Given here, once the
			 * frame is imported: the guest then keeps the pace of its own
			 * vblank (its refresh is the monitor's, SetRefreshRate) and we
			 * show the newest frame. VMCHAMP_GPUVIEW_ANSWER=paint answers
			 * after the paint (or 50 ms) instead: every late host paint
			 * then costs the guest a frame (live test 2026-12-17: 39 fps
			 * with 25 +- 7 ms against an even 60 fps here). */
			Pend *pd = g_new(Pend, 1);
			pd->inv = inv;
			pd->t = now;
			if (V.answer_at_import) {
				answer(pd);
				return;
			}
			V.pending = g_slist_prepend(V.pending, pd);
			if (!V.pending_timer)
				V.pending_timer = g_timeout_add(50, pending_timeout, NULL);
			return;
		}
	} else if (g_str_equal(m, "Disable")) {
		/* Black after 100 ms (black_timeout), the frame is kept: QEMU
		 * also says Disable when it releases the previous dmabuf, after
		 * the new scanout, and goes on with UpdateDMABUF for it. */
		S.disables++;
		if (!V.black_timer)
			V.black_timer = g_timeout_add(100, black_timeout, NULL);
		/* A Disable that lasts: the cached buffers are not needed. */
		if (!V.drop_timer)
			V.drop_timer = g_timeout_add(1000, drop_timeout, NULL);
	} else if (g_str_equal(m, "MouseSet")) {
		gint32 x, y, on;
		g_variant_get(p, "(iii)", &x, &y, &on);
		V.mouse_x = x;
		V.mouse_y = y;
		if (V.mouse_on != !!on) {
			V.mouse_on = !!on;
			apply_cursor();
		}
		if (!V.abs)
			gtk_widget_queue_draw(V.display);
	} else if (g_str_equal(m, "CursorDefine")) {
		gint32 w, h, hx, hy;
		GVariant *a;
		gsize n;
		g_variant_get(p, "(iiii@ay)", &w, &h, &hx, &hy, &a);
		const guint8 *src = g_variant_get_fixed_array(a, &n, 1);
		if (w > 0 && h > 0 && w <= 512 && h <= 512 && n >= (gsize)w * h * 4) {
			/* ARGB words, host endian: B G R A bytes. */
			GBytes *b = g_bytes_new(src, (gsize)w * h * 4);
			g_clear_object(&V.cursor_tex);
			g_clear_object(&V.cursor);
			V.cursor_tex = gdk_memory_texture_new(w, h, GDK_MEMORY_B8G8R8A8, b, (gsize)w * 4);
			g_bytes_unref(b);
			V.hot_x = CLAMP(hx, 0, w - 1);
			V.hot_y = CLAMP(hy, 0, h - 1);
			V.cursor = gdk_cursor_new_from_texture(V.cursor_tex, V.hot_x, V.hot_y, NULL);
			V.mouse_on = TRUE;
			apply_cursor();
		}
		g_variant_unref(a);
	} else {
		g_dbus_method_invocation_return_error(inv, G_DBUS_ERROR, G_DBUS_ERROR_UNKNOWN_METHOD, "no method %s", m);
		return;
	}
	g_dbus_method_invocation_return_value(inv, NULL);
}

static GVariant *on_listener_prop(GDBusConnection *c, const char *sender, const char *path, const char *iface,
	const char *prop, GError **err, gpointer data)
{
	if (g_str_equal(prop, "Interfaces")) {
		const char *ifs[] = { IF_MAP, IF_DMABUF2, NULL };
		return g_variant_new_strv(ifs, -1);
	}
	g_set_error(err, G_DBUS_ERROR, G_DBUS_ERROR_UNKNOWN_PROPERTY, "no property %s", prop);
	return NULL;
}

static const GDBusInterfaceVTable listener_vtable = { on_listener_call, on_listener_prop, NULL, { 0 } };

/* ---- painting, dump ---- */

static gboolean dump_now(gpointer d)
{
	V.dump_timer = 0;
	GdkTexture *t = V.disabled ? NULL : current_texture();
	if (!t)
		return G_SOURCE_REMOVE;
	char *tmp = g_strconcat(V.dump, ".tmp", NULL);
	if (gdk_texture_save_to_png(t, tmp))
		rename(tmp, V.dump);
	g_free(tmp);
	return G_SOURCE_REMOVE;
}

static void frame_changed(void)
{
	V.frame_seq++;
	if (V.display)
		gtk_widget_queue_draw(V.display);
	if (V.dump && !V.dump_timer)
		V.dump_timer = g_timeout_add(200, dump_now, NULL);
}

static void on_after_paint(GdkFrameClock *fc, gpointer d)
{
	if (V.drawn_seq != V.counted_seq) {
		V.counted_seq = V.drawn_seq;
		S.painted++;
	}
	if (V.pending)
		answer_pending();
}

/* The refresh rate of the monitor the window is on goes to QEMU (in
 * mHz), so the guest's display runs at it. An older QEMU has no
 * SetRefreshRate: its error answer goes unread, as SetUIInfo's would. */

static void on_refresh_changed(GObject *o, GParamSpec *ps, gpointer d)
{
	send_refresh();
}

static void send_refresh(void)
{
	GtkNative *n = gtk_widget_get_native(V.display);
	GdkSurface *surf = n ? gtk_native_get_surface(n) : NULL;
	if (!surf)
		return;
	GdkMonitor *mon = gdk_display_get_monitor_at_surface(gtk_widget_get_display(V.display), surf);
	if (mon != V.mon) {
		if (V.mon) {
			g_signal_handler_disconnect(V.mon, V.mon_handler);
			g_clear_object(&V.mon);
		}
		if (mon) {
			V.mon = g_object_ref(mon);
			V.mon_handler = g_signal_connect(mon, "notify::refresh-rate", G_CALLBACK(on_refresh_changed), NULL);
		}
	}
	V.refresh_mhz = mon ? gdk_monitor_get_refresh_rate(mon) : 0;
	if (V.refresh_mhz > 0 && V.refresh_mhz != V.sent_mhz) {
		V.sent_mhz = V.refresh_mhz;
		call(IF_CONSOLE, "SetRefreshRate", g_variant_new("(u)", (guint32)V.refresh_mhz));
	}
}

static void on_enter_monitor(GdkSurface *s, GdkMonitor *m, gpointer d)
{
	send_refresh();
}

static void on_realize(GtkWidget *w, gpointer d)
{
	GdkFrameClock *fc = gtk_widget_get_frame_clock(w);
	if (fc)
		g_signal_connect(fc, "after-paint", G_CALLBACK(on_after_paint), NULL);
	GtkNative *n = gtk_widget_get_native(w);
	GdkSurface *surf = n ? gtk_native_get_surface(n) : NULL;
	if (surf) {
		g_signal_connect(surf, "enter-monitor", G_CALLBACK(on_enter_monitor), NULL);
		g_signal_connect(surf, "leave-monitor", G_CALLBACK(on_enter_monitor), NULL);
	}
	send_refresh();
}

/* The window opens at the guest size: at the first frame or after 1 s. */
static void show_window(void)
{
	if (V.shown)
		return;
	V.shown = TRUE;
	if (V.w > 0 && V.h > 0)
		gtk_window_set_default_size(GTK_WINDOW(V.window), V.w, V.h);
	gtk_window_present(GTK_WINDOW(V.window));
}

static gboolean show_timeout(gpointer d)
{
	show_window();
	return G_SOURCE_REMOVE;
}

/* ---- connections ---- */

static void on_closed(GDBusConnection *c, gboolean remote, GError *err, gpointer d)
{
	static gboolean said;
	if (!said) /* both connections close */
		fprintf(stderr, "closed the display · the machine stopped\n");
	said = TRUE;
	quit(0);
}

static void on_listener_conn(GObject *src, GAsyncResult *res, gpointer d)
{
	GError *err = NULL;
	V.lconn = g_dbus_connection_new_finish(res, &err);
	if (!V.lconn) {
		fprintf(stderr, "error: the display listener did not connect · %s\n", err->message);
		g_error_free(err);
		quit(1);
		return;
	}
	g_dbus_connection_set_exit_on_close(V.lconn, FALSE);
	g_signal_connect(V.lconn, "closed", G_CALLBACK(on_closed), NULL);
	for (int i = 0; V.node->interfaces[i]; i++) {
		if (!g_dbus_connection_register_object(V.lconn, LISTENER_PATH, V.node->interfaces[i], &listener_vtable,
			    NULL, NULL, &err)) {
			fprintf(stderr, "error: %s\n", err->message);
			g_error_free(err);
			quit(1);
			return;
		}
	}
	g_dbus_connection_start_message_processing(V.lconn);
}

static void on_registered(GObject *src, GAsyncResult *res, gpointer d)
{
	GError *err = NULL;
	GVariant *r = g_dbus_connection_call_with_unix_fd_list_finish(G_DBUS_CONNECTION(src), NULL, res, &err);
	if (!r) {
		fprintf(stderr, "error: QEMU refused the display listener · %s\n", err->message);
		g_error_free(err);
		quit(1);
		return;
	}
	g_variant_unref(r);
}

static gboolean on_signal(gpointer d)
{
	quit(0);
	return G_SOURCE_REMOVE;
}

static gboolean on_close_request(GtkWindow *w, gpointer d)
{
	quit(0);
	return TRUE;
}

static int usage_error(const char *fmt, const char *arg)
{
	fprintf(stderr, "error: ");
	fprintf(stderr, fmt, arg);
	fprintf(stderr, "\n" USAGE);
	return 2;
}

int main(int argc, char **argv)
{
	const char *title = "vmchamp", *fdarg = NULL;
	GPtrArray *paste = g_ptr_array_new();
	for (int i = 1; i < argc; i++) {
		const char *a = argv[i], *v = NULL;
		const char *opts[] = { "--fd", "--title", "--dump-frame", "--paste" };
		int which = -1;
		for (int o = 0; o < 4; o++) {
			size_t l = strlen(opts[o]);
			if (!strncmp(a, opts[o], l) && (a[l] == 0 || a[l] == '=')) {
				which = o;
				v = a[l] == '=' ? a + l + 1 : NULL;
			}
		}
		if (!strcmp(a, "--help") || !strcmp(a, "-h")) {
			printf("Shows the screen of a vmchamp machine with a GPU (QEMU D-Bus display).\n"
			       "vmchamp starts it (start --desktop); fd N is a socket QEMU took with add_client.\n\n"
			       "usage:\n" USAGE);
			return 0;
		}
		if (which < 0)
			return usage_error("unknown argument %s", a);
		if (!v) {
			if (i + 1 >= argc)
				return usage_error("%s needs a value", a);
			v = argv[++i];
		}
		if (which == 0)
			fdarg = v;
		else if (which == 1)
			title = v;
		else if (which == 2)
			V.dump = v;
		else
			g_ptr_array_add(paste, (gpointer)v);
	}
	if (paste->len) {
		g_ptr_array_add(paste, NULL);
		paste_argv = (char **)g_ptr_array_free(paste, FALSE);
	} else {
		g_ptr_array_free(paste, TRUE);
	}
	if (!fdarg)
		return usage_error("%s is missing", "--fd");
	gint64 fd;
	struct stat st;
	if (!g_ascii_string_to_signed(fdarg, 10, 0, INT_MAX, &fd, NULL))
		return usage_error("--fd %s is not a number", fdarg);
	if (fstat((int)fd, &st) < 0 || !S_ISSOCK(st.st_mode))
		return usage_error("--fd %s is not an open socket", fdarg);
	fcntl((int)fd, F_SETFD, FD_CLOEXEC);

	if (!gtk_init_check()) {
		fprintf(stderr, "error: cannot open a display · no Wayland or X11 session\n");
		return 1;
	}
	V.loop = g_main_loop_new(NULL, FALSE);
	g_unix_signal_add(SIGTERM, on_signal, NULL);
	g_unix_signal_add(SIGINT, on_signal, NULL);
	g_unix_signal_add(SIGHUP, on_signal, NULL);

	/* The display connection: QEMU is the server of the D-Bus auth. */
	GError *err = NULL;
	GSocket *sock = g_socket_new_from_fd((int)fd, &err);
	if (!sock) {
		fprintf(stderr, "error: --fd %s · %s\n", fdarg, err->message);
		return 1;
	}
	GSocketConnection *sc = g_socket_connection_factory_create_connection(sock);
	V.conn = g_dbus_connection_new_sync(G_IO_STREAM(sc), NULL, G_DBUS_CONNECTION_FLAGS_AUTHENTICATION_CLIENT, NULL,
		NULL, &err);
	g_object_unref(sc);
	g_object_unref(sock);
	if (!V.conn) {
		fprintf(stderr, "error: no D-Bus display on fd %s · %s\n", fdarg, err->message);
		return 1;
	}
	g_dbus_connection_set_exit_on_close(V.conn, FALSE);
	g_signal_connect(V.conn, "closed", G_CALLBACK(on_closed), NULL);

	V.window = gtk_window_new();
	gtk_window_set_title(GTK_WINDOW(V.window), title);
	V.display = g_object_new(GV_TYPE_DISPLAY, NULL);
	gtk_window_set_child(GTK_WINDOW(V.window), V.display);
	V.none = gdk_cursor_new_from_name("none", NULL);
	g_signal_connect(V.window, "close-request", G_CALLBACK(on_close_request), NULL);
	g_signal_connect(V.window, "notify::is-active", G_CALLBACK(on_active), NULL);
	g_signal_connect(V.display, "realize", G_CALLBACK(on_realize), NULL);

	GtkEventController *k = gtk_event_controller_key_new();
	gtk_event_controller_set_propagation_phase(k, GTK_PHASE_CAPTURE);
	g_signal_connect(k, "key-pressed", G_CALLBACK(on_key_pressed), NULL);
	g_signal_connect(k, "key-released", G_CALLBACK(on_key_released), NULL);
	gtk_widget_add_controller(V.window, k);
	GtkEventController *mo = gtk_event_controller_motion_new();
	g_signal_connect(mo, "motion", G_CALLBACK(on_motion), NULL);
	g_signal_connect(mo, "leave", G_CALLBACK(on_leave), NULL);
	gtk_widget_add_controller(V.display, mo);
	GtkEventController *lg = gtk_event_controller_legacy_new();
	g_signal_connect(lg, "event", G_CALLBACK(on_event), NULL);
	gtk_widget_add_controller(V.display, lg);

	/* Mouse mode: absolute with a tablet, relative otherwise. */
	g_dbus_connection_signal_subscribe(V.conn, NULL, "org.freedesktop.DBus.Properties", "PropertiesChanged",
		CONSOLE_PATH, IF_MOUSE, G_DBUS_SIGNAL_FLAGS_NONE, on_props_changed, NULL, NULL);
	g_dbus_connection_call(V.conn, NULL, CONSOLE_PATH, "org.freedesktop.DBus.Properties", "Get",
		g_variant_new("(ss)", IF_MOUSE, "IsAbsolute"), G_VARIANT_TYPE("(v)"), G_DBUS_CALL_FLAGS_NONE, -1, NULL,
		on_abs, NULL);

	/* The listener: a second socketpair, our end a D-Bus client too (QEMU
	 * authenticates as the server once it has the other end). */
	int sp[2];
	if (socketpair(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0, sp) < 0) {
		fprintf(stderr, "error: socketpair · %s\n", g_strerror(errno));
		return 1;
	}
	V.node = g_dbus_node_info_new_for_xml(listener_xml, NULL);
	GSocket *ls = g_socket_new_from_fd(sp[0], &err);
	if (!ls) {
		fprintf(stderr, "error: socketpair · %s\n", err->message);
		return 1;
	}
	GSocketConnection *lsc = g_socket_connection_factory_create_connection(ls);
	g_dbus_connection_new(G_IO_STREAM(lsc), NULL,
		G_DBUS_CONNECTION_FLAGS_AUTHENTICATION_CLIENT | G_DBUS_CONNECTION_FLAGS_DELAY_MESSAGE_PROCESSING, NULL,
		NULL, on_listener_conn, NULL);
	g_object_unref(lsc);
	g_object_unref(ls);
	GUnixFDList *fdl = g_unix_fd_list_new_from_array(&sp[1], 1); /* takes sp[1] */
	g_dbus_connection_call_with_unix_fd_list(V.conn, NULL, CONSOLE_PATH, IF_CONSOLE, "RegisterListener",
		g_variant_new("(h)", 0), NULL, G_DBUS_CALL_FLAGS_NONE, -1, fdl, NULL, on_registered, NULL);
	g_object_unref(fdl);

	g_timeout_add(1000, show_timeout, NULL);
	const char *ans = g_getenv("VMCHAMP_GPUVIEW_ANSWER");
	V.answer_at_import = !(ans && g_str_equal(ans, "paint"));
	const char *stats = g_getenv("VMCHAMP_GPUVIEW_STATS");
	if (stats && g_str_equal(stats, "1")) {
		S.on = TRUE;
		g_timeout_add(1000, stats_tick, NULL);
	}
	g_main_loop_run(V.loop);

	/* Nothing stays pressed in the guest. */
	release_all();
	answer_pending();
	/* The imports go (their GL part from idle callbacks). */
	clear_frame();
	cache_flush();
	for (int i = 0; i < 100 && g_main_context_iteration(NULL, FALSE); i++)
		;
	if (!g_dbus_connection_is_closed(V.conn))
		g_dbus_connection_flush_sync(V.conn, NULL, NULL);
	return V.status;
}
