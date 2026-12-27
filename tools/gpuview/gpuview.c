// SPDX-License-Identifier: GPL-3.0-only
/*
 * vmchamp-gpuview: shows the screen of a vmchamp machine, with keyboard,
 * mouse and paste. The source of the frames is QEMU's D-Bus display for
 * vm machines (src_dbus.c, Linux), the display socket of vmchamp-krun for
 * vm machines on macOS (src_krun.c) or a VNC server (src_vnc.c: a
 * machine's Xvnc through vmchamp's forward), vmchamp runs it as
 *
 *   vmchamp-gpuview --fd N --title TEXT [--paste ARG]...
 *   vmchamp-gpuview --krun SOCKET --title TEXT [--clip ARG]...
 *   vmchamp-gpuview --vnc SOCKET --title TEXT
 *
 * --no-clipboard (setting clipboard no): nothing from the host's
 * clipboard goes in, nothing of the machine's comes out. Without it the
 * machine's copies reach the host's clipboard only while the window has
 * the keyboard focus; what comes without it is dropped, not kept for
 * later, so a program in the machine cannot replace what you copy on the
 * host while you work elsewhere.
 *
 * This file is the core: one SDL3 window drawn with OpenGL ES 2 (EGL), the
 * keyboard (by key position: the guest's layout decides), the mouse, the
 * host's clipboard. It knows no GLib and no D-Bus (view.h is the
 * interface), so the same core can show other sources and build where
 * SDL3 does; the dmabuf import (EGL) is Linux only.
 *
 * Frames: a guest GPU buffer (dmabuf) is imported through EGL as a GL
 * texture, implicitly when QEMU sends no modifier (a native context GPU:
 * the layout is in the kernel's buffer metadata), as QEMU's own GTK UI
 * does: no copy through the CPU. A frame in memory (a shared memfd of a
 * guest without GPU, or bytes in the message) is uploaded to a texture,
 * after the first time only the rows the guest changed.
 *
 * Why C and SDL3 statically: vmchamp is CGO_ENABLED=0 and static; the
 * viewer needs the host's GL driver (Mesa), so it is dynamic, but only
 * against glibc: SDL3 loads Wayland, X11, libdecor and EGL itself at run
 * time (dlopen), GLib (for GDBus) is linked in. Built in
 * tools/release/Dockerfile (stage gpuview), shipped in the viewer bundle;
 * docs/dev/viewer-static.md.
 *
 * On macOS: desktop OpenGL 2.1 instead of GLES (the same shaders), no
 * EGL and no dmabufs (src_krun.c sends shared memory), SDL3 linked in
 * whole (tools/vmassets-darwin/build.sh). Key codes come from SDL's
 * scancodes (scancode.h), Cmd+V is a paste key too, and the Cmd keys act
 * as in a Mac program (cmdkeys.h: Cmd+C/V/X/A/Z; Cmd+Q/H/W do nothing,
 * also not in the viewer's menu, gpuview_mac.m). The window size goes
 * to the guest in points, not pixels: on a Retina screen the guest's
 * desktop would be tiny at 2 pixels a point, so the guest gets a mode of
 * the window's logical size, drawn scaled up.
 *
 * Exit: 0 when the window is closed (the machine keeps running) or when
 * the source ends (the machine stopped; one line on stderr), 2 for bad
 * arguments, 1 for other errors.
 *
 * --paste ARG (repeated) is the command that sets the guest's clipboard
 * from stdin, run on a paste key (see "paste" below); none: no paste.
 * --copy ARG (repeated) is the command that prints the guest's copies
 * (see "copy" below), run while the window is open; none: the source's
 * own way, if it has one.
 * --clip ARG (repeated) instead is a command that runs as long as the
 * window and carries the clipboard both ways (see "clipboard channel").
 *
 * Debug: --dump-frame FILE writes the frame shown as PNG (after changes,
 * at most every 200 ms), for tests without a screen grabber.
 * VMCHAMP_GPUVIEW_STATS=1: one line of counts a second on stderr.
 * VMCHAMP_GPUVIEW_DEBUG=1: more on stderr (updates, focus, clipboard, the
 * steps of drawing with wl_shm). The first line says how it draws.
 * VMCHAMP_GPUVIEW_VSYNC=1: GL waits for the vblank; VMCHAMP_GPUVIEW_ANSWER=paint:
 * QEMU's frames are answered after the paint (see src_dbus.c).
 *
 * Without a real GPU (GL is Mesa's llvmpipe, or there is no GL) the frame
 * is drawn without GL, only the rows that changed (see "drawing without
 * OpenGL"): X11 into SDL's window surface, Wayland into shared memory
 * buffers of our own (wlshm.c).
 * VMCHAMP_GPUVIEW_RENDER=gl or soft chooses.
 *
 * Ctrl+Alt+F: fullscreen on and off. In fullscreen the host's keyboard
 * shortcuts go to the guest (see keyboard_grab).
 */
#define _GNU_SOURCE
#include <errno.h>
#include <limits.h>
#include <fcntl.h>
#include <signal.h>
#include <spawn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <fcntl.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <unistd.h>

#include <SDL3/SDL.h>

#include "icon.h"
#include "cmdkeys.h"
#include "view.h"
#include "bounds.h"
#include "cliptext.h"
#ifdef __APPLE__
void mac_menu_keys(void); /* gpuview_mac.m */
uint32_t mac_char(int raw, bool shift, bool caps, bool option, bool *dead);
#include "scancode.h"
#endif
#include "wlshm.h"
#include "hostkeys.h"
#include "repeat.h"

#define PROG "vmchamp-gpuview"
#define USAGE \
	"  " PROG " --fd N --title TEXT [--paste ARG]... [--copy ARG]... [--no-clipboard]\n" \
	"  " PROG " --krun SOCKET --title TEXT [--clip ARG]... [--no-clipboard]\n" \
	"  " PROG " --vnc SOCKET --title TEXT [--no-clipboard]\n"

#define DRM_MOD_INVALID 0x00ffffffffffffffULL
#define DRM_MOD_LINEAR 0ULL
#define FOURCC(a, b, c, d) ((uint32_t)(a) | ((uint32_t)(b) << 8) | ((uint32_t)(c) << 16) | ((uint32_t)(d) << 24))

#define MIN_(a, b) ((a) < (b) ? (a) : (b))
#define MAX_(a, b) ((a) > (b) ? (a) : (b))
#define CLAMP_(v, lo, hi) ((v) < (lo) ? (lo) : (v) > (hi) ? (hi) : (v))

SourceArgs source_args = { .fd = -1 };
/* src_krun.c is optional on Linux (only macOS has vmchamp-krun's display) */
extern const SourceOps src_krun __attribute__((weak));

#ifdef __linux__
static const SourceOps *src = &src_dbus;
#else
static const SourceOps *src = NULL;
#endif

/* ---- the command queue: sources -> core ---- */

static SDL_Mutex *q_lock;
static Cmd *q_head, **q_tail = &q_head;
static bool q_woken;
static size_t q_bytes; /* the data of the commands not yet taken */
static Uint32 ev_wake, ev_paste_done, ev_quit, ev_clip_ack, ev_clip_end;

Cmd *view_cmd(CmdKind kind, size_t len)
{
	Cmd *c = SDL_calloc(1, sizeof(Cmd) + len);
	if (!c) {
		fprintf(stderr, "error: out of memory\n");
		_exit(1);
	}
	c->kind = kind;
	c->len = len;
	return c;
}

void view_post(Cmd *c)
{
	c->next = NULL;
	SDL_LockMutex(q_lock);
	*q_tail = c;
	q_tail = &c->next;
	q_bytes += c->len;
	bool wake = !q_woken;
	q_woken = true;
	SDL_UnlockMutex(q_lock);
	if (wake) {
		SDL_Event e = { .type = ev_wake };
		SDL_PushEvent(&e);
	}
}

static Cmd *take_cmds(void)
{
	SDL_LockMutex(q_lock);
	Cmd *c = q_head;
	q_head = NULL;
	q_tail = &q_head;
	q_woken = false;
	q_bytes = 0;
	SDL_UnlockMutex(q_lock);
	return c;
}

size_t view_queued(void)
{
	SDL_LockMutex(q_lock);
	size_t n = q_bytes;
	SDL_UnlockMutex(q_lock);
	return n;
}

static void cmd_free(Cmd *c)
{
	for (int i = 0; i < c->nfd; i++)
		if (c->fd[i] >= 0)
			close(c->fd[i]);
	SDL_free(c);
}

/* ---- timers (on the core's thread) ---- */

enum { T_BLACK, T_DROP, T_SHOW, T_UI, T_PASTE, T_STATS, T_DUMP, T_PENDING, T_N };
static Uint64 timer_at[T_N]; /* ns; 0 off */

static Uint64 now_ns(void)
{
	return SDL_GetTicksNS();
}

static void timer_set(int t, Uint32 ms)
{
	timer_at[t] = now_ns() + (Uint64)ms * 1000000;
}

static void timer_once(int t, Uint32 ms)
{
	if (!timer_at[t])
		timer_set(t, ms);
}

static void timer_off(int t)
{
	timer_at[t] = 0;
}

/* ---- state ---- */

#define DAMAGE_N 8

/* A frame in CPU memory with its texture: the heap frame (Scanout,
 * Update) or a shared map (ScanoutMap), or a dmabuf read as linear. The
 * texture is stride/4 pixels wide (32-bit formats), so changed rows go up
 * whole with no GL_UNPACK_ROW_LENGTH (GLES 2). */
typedef struct {
	uint8_t *base; /* the frame at base + off */
	size_t len, off;
	bool mapped; /* munmap, else free */
	int w, h, stride;
	uint32_t fmt;
	unsigned tex;
	int texw;
	bool uploaded;
	/* rows changed since the upload: bands [b0, b1), sorted, apart */
	int nb, b0[DAMAGE_N], b1[DAMAGE_N];
	/* a cached map: its memfd */
	dev_t dev;
	ino_t ino;
	Uint64 used;
} Surf;


/* A dmabuf, kept open (the import cache): a guest compositor flips
 * between 2 or 3 buffers, and QEMU sends each flip as a scanout with a
 * new fd of the same buffer; known by the inodes of its fds. */
typedef struct {
	bool used_slot;
	dev_t dev[MAX_PLANES];
	ino_t ino[MAX_PLANES];
	int nfd, planes, bw, bh;
	uint32_t fourcc, offs[MAX_PLANES], strides[MAX_PLANES];
	uint64_t mod;
	int fd[MAX_PLANES];
	void *img;    /* EGLImage, NULL: not imported */
	unsigned tex; /* GL texture of img */
	Surf *lin;    /* no import: the buffer mapped, read as linear */
	Uint64 used;
} Dmabuf;

#define MAPS_N 4
#define CACHE_N 4

enum { SRC_NONE, SRC_SURF, SRC_DMABUF };

static struct {
	int status;
	bool quit;
	SDL_Window *win;
	SDL_GLContext gl;
	bool shown, wayland, no_clip;
	bool soft;      /* drawn without GL: the window surface */
	bool wls;       /* soft on Wayland: our shm buffers (wlshm.c) */
	bool soft_full; /* the window surface needs the whole frame */
	SDL_Surface *ws;
	int soft_w, soft_h;
	bool cur_drawn; /* the pointer is in the window surface at cur_rect */
	SDL_Rect cur_rect;
	bool focused; /* the window has the keyboard: only then the guest's copies reach the host */
	const char *title, *dump;

	/* the frame */
	int kind;
	Surf *surf;     /* SRC_SURF: heap or a map */
	Dmabuf *dmabuf; /* SRC_DMABUF */
	int w, h, sx, sy, bw, bh; /* the scanout in its buffer */
	bool flip;
	bool disabled; /* black until the next frame */
	bool warned;
	bool redraw;
	Uint64 frame_seq, drawn_seq;

	/* answers of UpdateDMABUF after the paint */
	void *pending[64];
	Uint64 pending_t[64];
	int npending;

	/* placement of the frame in the window (pixels) */
	double ox, oy, scale;

	/* the cursor */
	SDL_Cursor *cursor;
	uint8_t *cur_px;
	int cur_w, cur_h, hot_x, hot_y, mouse_x, mouse_y;
	unsigned cur_tex;
	bool cur_dirty;
	bool mouse_on;

	/* input */
	bool abs;
	bool have_last;
	double acc_x, acc_y, acc_scroll;
	int last_abs_x, last_abs_y;
	uint8_t keys[1024 / 8];
	uint32_t syms[1024]; /* the keysym each key down was sent with */
	bool buttons[BTN_N];

	/* window size and monitor, as sent */
	int ui_w, ui_h;
	int refresh_mhz, sent_mhz;
} V = { .last_abs_x = -1 };

static Surf heap;
static Surf maps[MAPS_N];
static Uint64 maps_clock;
static Dmabuf cache[CACHE_N];
static Uint64 cache_clock;

/* ---- stats (VMCHAMP_GPUVIEW_STATS=1): one line a second on stderr ---- */

static struct {
	bool on, debug;
	unsigned scanouts, updates, painted, imports, hits, timeouts, answers, iv_n, disables, black, partial;
	Uint64 copied; /* bytes of frames sent in the message (Scanout, Update) */
	double imp_sum, imp_max, ans_sum, ans_max, iv_sum, iv_sq, iv_max, up_mib;
	Uint64 last_update;
} S;

static double ms_since(Uint64 t0)
{
	return (now_ns() - t0) / 1e6;
}

static void stat_add(double v, double *sum, double *max)
{
	*sum += v;
	if (v > *max)
		*max = v;
}

static double sqrt_(double v)
{
	double x = v > 1 ? v : 1;
	if (v <= 0)
		return 0;
	for (int i = 0; i < 40; i++)
		x = 0.5 * (x + v / x);
	return x;
}

static void stat_update(void)
{
	Uint64 now = now_ns();
	S.updates++;
	if (S.last_update) {
		double iv = (now - S.last_update) / 1e6;
		S.iv_n++;
		S.iv_sq += iv * iv;
		stat_add(iv, &S.iv_sum, &S.iv_max);
	}
	S.last_update = now;
}

static void stats_tick(void)
{
	double iv_avg = S.iv_n ? S.iv_sum / S.iv_n : 0;
	double iv_sd = S.iv_n ? sqrt_(MAX_(S.iv_sq / S.iv_n - iv_avg * iv_avg, 0)) : 0;
	fprintf(stderr,
		"stats · scanouts %u · updates %u · painted %u · imports %u avg %.2f max %.2f ms"
		" · answer avg %.2f max %.2f ms · timeouts %u · interval avg %.2f sd %.2f max %.2f ms"
		" · cache hits %u · partial %u · disables %u · black %u · copied %.1f MiB · uploaded %.1f MiB"
		" · monitor %.2f Hz\n",
		S.scanouts, S.updates, S.painted, S.imports, S.imports ? S.imp_sum / S.imports : 0, S.imp_max,
		S.answers ? S.ans_sum / S.answers : 0, S.ans_max, S.timeouts, iv_avg, iv_sd, S.iv_max, S.hits, S.partial,
		S.disables, S.black, S.copied / 1048576.0, S.up_mib, V.refresh_mhz / 1000.0);
	Uint64 last = S.last_update;
	bool on = S.on, debug = S.debug;
	memset(&S, 0, sizeof(S));
	S.on = on;
	S.debug = debug;
	S.last_update = last;
}

/* ---- GL ---- */

#define GL_TEXTURE_2D 0x0DE1
#define GL_TEXTURE_MAG_FILTER 0x2800
#define GL_TEXTURE_MIN_FILTER 0x2801
#define GL_TEXTURE_WRAP_S 0x2802
#define GL_TEXTURE_WRAP_T 0x2803
#define GL_NEAREST 0x2600
#define GL_LINEAR 0x2601
#define GL_CLAMP_TO_EDGE 0x812F
#define GL_RGBA 0x1908
#define GL_UNSIGNED_BYTE 0x1401
#define GL_COLOR_BUFFER_BIT 0x4000
#define GL_TRIANGLE_STRIP 0x0005
#define GL_FLOAT 0x1406
#define GL_VERTEX_SHADER 0x8B31
#define GL_FRAGMENT_SHADER 0x8B30
#define GL_COMPILE_STATUS 0x8B81
#define GL_LINK_STATUS 0x8B82
#define GL_BLEND 0x0BE2
#define GL_SRC_ALPHA 0x0302
#define GL_ONE_MINUS_SRC_ALPHA 0x0303
#define GL_UNPACK_ALIGNMENT 0x0CF5
#define GL_PACK_ALIGNMENT 0x0D05
#define GL_FRAMEBUFFER 0x8D40
#define GL_COLOR_ATTACHMENT0 0x8CE0
#define GL_FRAMEBUFFER_COMPLETE 0x8CD5
#define GL_SCISSOR_TEST 0x0C11
#define GL_EXTENSIONS 0x1F03
#define GL_MAX_TEXTURE_SIZE 0x0D33
#define GL_RENDERER 0x1F01

#ifdef __APPLE__
#define GL_NAME "OpenGL 2.1"
#else
#define GL_NAME "OpenGL ES 2"
#endif

static struct {
	void (*GenTextures)(int, unsigned *);
	void (*DeleteTextures)(int, const unsigned *);
	void (*BindTexture)(unsigned, unsigned);
	void (*TexParameteri)(unsigned, unsigned, int);
	void (*TexImage2D)(unsigned, int, int, int, int, int, unsigned, unsigned, const void *);
	void (*TexSubImage2D)(unsigned, int, int, int, int, int, unsigned, unsigned, const void *);
	void (*PixelStorei)(unsigned, int);
	void (*Viewport)(int, int, int, int);
	void (*ClearColor)(float, float, float, float);
	void (*Clear)(unsigned);
	void (*Enable)(unsigned);
	void (*Disable)(unsigned);
	void (*BlendFunc)(unsigned, unsigned);
	unsigned (*CreateShader)(unsigned);
	void (*ShaderSource)(unsigned, int, const char *const *, const int *);
	void (*CompileShader)(unsigned);
	void (*GetShaderiv)(unsigned, unsigned, int *);
	void (*GetShaderInfoLog)(unsigned, int, int *, char *);
	unsigned (*CreateProgram)(void);
	void (*AttachShader)(unsigned, unsigned);
	void (*BindAttribLocation)(unsigned, unsigned, const char *);
	void (*LinkProgram)(unsigned);
	void (*GetProgramiv)(unsigned, unsigned, int *);
	void (*UseProgram)(unsigned);
	int (*GetUniformLocation)(unsigned, const char *);
	void (*Uniform1i)(int, int);
	void (*Uniform1f)(int, float);
	void (*UniformMatrix4fv)(int, int, unsigned char, const float *);
	void (*VertexAttribPointer)(unsigned, int, unsigned, unsigned char, int, const void *);
	void (*EnableVertexAttribArray)(unsigned);
	void (*DrawArrays)(unsigned, int, int);
	void (*GenFramebuffers)(int, unsigned *);
	void (*DeleteFramebuffers)(int, const unsigned *);
	void (*BindFramebuffer)(unsigned, unsigned);
	void (*FramebufferTexture2D)(unsigned, unsigned, unsigned, unsigned, int);
	unsigned (*CheckFramebufferStatus)(unsigned);
	void (*ReadPixels)(int, int, int, int, unsigned, unsigned, void *);
	void (*GetIntegerv)(unsigned, int *);
	unsigned (*GetError)(void);
	void (*Flush)(void);
	void (*EGLImageTargetTexture2DOES)(unsigned, void *);
	const unsigned char *(*GetString)(unsigned);
	unsigned prog;
	int u_m, u_alpha, u_tex;
	int max_tex;
} GL;

static const char vs_src[] = "attribute vec2 p;\n"
			     "attribute vec2 t;\n"
			     "varying vec2 v;\n"
			     "void main() { gl_Position = vec4(p, 0.0, 1.0); v = t; }\n";
static const char fs_src[] = "#ifdef GL_ES\n"
			     "precision mediump float;\n"
			     "#endif\n"
			     "uniform sampler2D s;\n"
			     "uniform mat4 m;\n"
			     "uniform float a;\n"
			     "varying vec2 v;\n"
			     "void main() { vec4 c = texture2D(s, v); gl_FragColor = vec4((m * c).rgb, mix(1.0, c.a, a)); }\n";

static unsigned shader(unsigned type, const char *text)
{
	unsigned s = GL.CreateShader(type);
	GL.ShaderSource(s, 1, &text, NULL);
	GL.CompileShader(s);
	int ok = 0;
	GL.GetShaderiv(s, GL_COMPILE_STATUS, &ok);
	if (!ok) {
		char log[512] = "";
		GL.GetShaderInfoLog(s, sizeof(log), NULL, log);
		fprintf(stderr, "error: GL shader · %s\n", log);
	}
	return s;
}

static bool gl_init(void)
{
#define L(f) (*(void **)&GL.f = (void *)SDL_GL_GetProcAddress("gl" #f), GL.f != NULL)
	if (!(L(GenTextures) && L(DeleteTextures) && L(BindTexture) && L(TexParameteri) && L(TexImage2D) &&
		    L(TexSubImage2D) && L(PixelStorei) && L(Viewport) && L(ClearColor) && L(Clear) && L(Enable) &&
		    L(Disable) && L(BlendFunc) && L(CreateShader) && L(ShaderSource) && L(CompileShader) &&
		    L(GetShaderiv) && L(GetShaderInfoLog) && L(CreateProgram) && L(AttachShader) &&
		    L(BindAttribLocation) && L(LinkProgram) && L(GetProgramiv) && L(UseProgram) &&
		    L(GetUniformLocation) && L(Uniform1i) && L(Uniform1f) && L(UniformMatrix4fv) &&
		    L(VertexAttribPointer) && L(EnableVertexAttribArray) && L(DrawArrays) && L(GenFramebuffers) &&
		    L(DeleteFramebuffers) && L(BindFramebuffer) && L(FramebufferTexture2D) &&
		    L(CheckFramebufferStatus) && L(ReadPixels) && L(GetIntegerv) && L(GetError) && L(Flush))) {
		fprintf(stderr, "error: " GL_NAME " is incomplete\n");
		return false;
	}
	(void)L(EGLImageTargetTexture2DOES);
	(void)L(GetString);
#undef L
	GL.prog = GL.CreateProgram();
	GL.AttachShader(GL.prog, shader(GL_VERTEX_SHADER, vs_src));
	GL.AttachShader(GL.prog, shader(GL_FRAGMENT_SHADER, fs_src));
	GL.BindAttribLocation(GL.prog, 0, "p");
	GL.BindAttribLocation(GL.prog, 1, "t");
	GL.LinkProgram(GL.prog);
	int ok = 0;
	GL.GetProgramiv(GL.prog, GL_LINK_STATUS, &ok);
	if (!ok) {
		fprintf(stderr, "error: GL program did not link\n");
		return false;
	}
	GL.UseProgram(GL.prog);
	GL.u_m = GL.GetUniformLocation(GL.prog, "m");
	GL.u_alpha = GL.GetUniformLocation(GL.prog, "a");
	GL.Uniform1i(GL.GetUniformLocation(GL.prog, "s"), 0);
	GL.EnableVertexAttribArray(0);
	GL.EnableVertexAttribArray(1);
	GL.PixelStorei(GL_UNPACK_ALIGNMENT, 4);
	GL.PixelStorei(GL_PACK_ALIGNMENT, 4);
	GL.GetIntegerv(GL_MAX_TEXTURE_SIZE, &GL.max_tex);
	return true;
}

static unsigned tex_new(void)
{
	unsigned t = 0;
	GL.GenTextures(1, &t);
	GL.BindTexture(GL_TEXTURE_2D, t);
	GL.TexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, GL_LINEAR);
	GL.TexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, GL_LINEAR);
	GL.TexParameteri(GL_TEXTURE_2D, GL_TEXTURE_WRAP_S, GL_CLAMP_TO_EDGE);
	GL.TexParameteri(GL_TEXTURE_2D, GL_TEXTURE_WRAP_T, GL_CLAMP_TO_EDGE);
	return t;
}

static void tex_free(unsigned *t)
{
	if (*t)
		GL.DeleteTextures(1, t);
	*t = 0;
}

/* The colour matrix for a frame's bytes uploaded as RGBA: out.rgb =
 * (c[r], c[g], c[b]); column-major. */
static void swizzle(float m[16], int r, int g, int b)
{
	memset(m, 0, sizeof(float) * 16);
	m[r * 4 + 0] = 1;
	m[g * 4 + 1] = 1;
	m[b * 4 + 2] = 1;
	m[3 * 4 + 3] = 1;
}

/* The matrix of a 32-bit pixman format, false: not one we upload. The
 * bytes in memory (little endian): a8r8g8b8 B G R A, a8b8g8r8 R G B A,
 * b8g8r8a8 A R G B, r8g8b8a8 A B G R. */
static bool fmt_matrix(uint32_t fmt, float m[16])
{
	if ((fmt >> 24) != 32 || ((fmt >> 8) & 0xf) != 8 || ((fmt >> 4) & 0xf) != 8 || (fmt & 0xf) != 8)
		return false;
	switch ((fmt >> 16) & 0xff) {
	case PT_ARGB: swizzle(m, 2, 1, 0); return true;
	case PT_ABGR: swizzle(m, 0, 1, 2); return true;
	case PT_BGRA: swizzle(m, 1, 2, 3); return true;
	case PT_RGBA: swizzle(m, 3, 2, 1); return true;
	}
	return false;
}

/* r5g6b5 and 24-bit rows to B G R X words (pixman a8r8g8b8). */
static void convert_rows(const Surf *s, int y0, int y1, uint8_t *dst)
{
	int bpp = (s->fmt >> 24) / 8;
	for (int y = y0; y < y1; y++) {
		const uint8_t *row = s->base + s->off + (size_t)y * s->stride;
		uint8_t *d = dst + (size_t)(y - y0) * s->w * 4;
		for (int x = 0; x < s->w; x++) {
			if (bpp == 2) {
				uint16_t v = row[2 * x] | (row[2 * x + 1] << 8);
				d[4 * x + 0] = ((v & 0x1f) * 527 + 23) >> 6;
				d[4 * x + 1] = (((v >> 5) & 0x3f) * 259 + 33) >> 6;
				d[4 * x + 2] = (((v >> 11) & 0x1f) * 527 + 23) >> 6;
			} else if (((s->fmt >> 16) & 0xff) == PT_ABGR) { /* R G B */
				d[4 * x + 0] = row[3 * x + 2];
				d[4 * x + 1] = row[3 * x + 1];
				d[4 * x + 2] = row[3 * x + 0];
			} else { /* B G R */
				memcpy(d + 4 * x, row + 3 * x, 3);
			}
			d[4 * x + 3] = 0xff;
		}
	}
}

static bool fmt_supported(uint32_t fmt)
{
	float m[16];
	return fmt_matrix(fmt, m) || fmt == PIX_R5G6B5 || fmt == PIXFMT(24, PT_ARGB, 0, 8, 8, 8) ||
		fmt == PIXFMT(24, PT_ABGR, 0, 8, 8, 8);
}

/* The texture of a frame in memory up to date: the whole frame the first
 * time, then the rows changed since. */
static bool surf_upload(Surf *s)
{
	bool direct = (s->fmt >> 24) == 32;
	int texw = direct ? s->stride / 4 : s->w;
	if (!fmt_supported(s->fmt) || (direct && s->stride % 4) || texw > GL.max_tex || s->h > GL.max_tex) {
		if (!V.warned)
			fprintf(stderr, "warning: cannot show the frame · pixel format 0x%08x, %dx%d stride %d\n", s->fmt,
				s->w, s->h, s->stride);
		V.warned = true;
		return false;
	}
	if (!s->tex || s->texw != texw) {
		tex_free(&s->tex);
		s->tex = tex_new();
		s->texw = texw;
		GL.TexImage2D(GL_TEXTURE_2D, 0, GL_RGBA, texw, s->h, 0, GL_RGBA, GL_UNSIGNED_BYTE, NULL);
		s->uploaded = false;
	}
	if (!s->uploaded) {
		s->nb = 1;
		s->b0[0] = 0;
		s->b1[0] = s->h;
	}
	if (!s->nb) {
		S.hits++;
		return true;
	}
	GL.BindTexture(GL_TEXTURE_2D, s->tex);
	for (int i = 0; i < s->nb; i++) {
		int y0 = CLAMP_(s->b0[i], 0, s->h), y1 = CLAMP_(s->b1[i], 0, s->h);
		if (y0 >= y1)
			continue;
		if (direct) {
			GL.TexSubImage2D(GL_TEXTURE_2D, 0, 0, y0, texw, y1 - y0, GL_RGBA, GL_UNSIGNED_BYTE,
				s->base + s->off + (size_t)y0 * s->stride);
		} else {
			uint8_t *tmp = SDL_malloc((size_t)texw * 4 * (y1 - y0));
			if (!tmp)
				return false;
			convert_rows(s, y0, y1, tmp);
			GL.TexSubImage2D(GL_TEXTURE_2D, 0, 0, y0, texw, y1 - y0, GL_RGBA, GL_UNSIGNED_BYTE, tmp);
			SDL_free(tmp);
		}
		S.up_mib += (double)texw * 4 * (y1 - y0) / 1048576.0;
	}
	s->nb = 0;
	if (s->uploaded)
		S.partial++;
	else
		S.imports++;
	s->uploaded = true;
	return true;
}

/* Rows [y, y + h) changed: merged into the bands; when there are too
 * many, the two closest become one. */
static void surf_damage(Surf *s, int y, int h)
{
	/* only rows of the frame: the numbers come from the source */
	if (!s->base || h <= 0 || y >= s->h || (int64_t)y + h <= 0)
		return;
	int a = MAX_(y, 0), b = (int)MIN_((int64_t)y + h, (int64_t)s->h);
	int i = 0;
	while (i < s->nb && s->b1[i] < a)
		i++;
	/* bands i.. that touch [a, b) melt into it */
	int j = i;
	while (j < s->nb && s->b0[j] <= b) {
		a = MIN_(a, s->b0[j]);
		b = MAX_(b, s->b1[j]);
		j++;
	}
	memmove(s->b0 + i + 1, s->b0 + j, sizeof(int) * (s->nb - j));
	memmove(s->b1 + i + 1, s->b1 + j, sizeof(int) * (s->nb - j));
	s->nb -= j - i - 1;
	s->b0[i] = a;
	s->b1[i] = b;
	if (s->nb > DAMAGE_N - 1) {
		int k = 0;
		for (int m = 1; m < s->nb - 1; m++)
			if (s->b0[m + 1] - s->b1[m] < s->b0[k + 1] - s->b1[k])
				k = m;
		s->b1[k] = s->b1[k + 1];
		memmove(s->b0 + k + 1, s->b0 + k + 2, sizeof(int) * (s->nb - k - 2));
		memmove(s->b1 + k + 1, s->b1 + k + 2, sizeof(int) * (s->nb - k - 2));
		s->nb--;
	}
}

static void surf_clear(Surf *s)
{
	tex_free(&s->tex);
	if (s->base) {
		if (s->mapped)
			munmap(s->base, s->len);
		else
			SDL_free(s->base);
	}
	memset(s, 0, sizeof(*s));
}

/* ---- implicit dmabufs through EGL ----
 *
 * QEMU sends DRM_FORMAT_MOD_INVALID for the guest scanouts of a native
 * context GPU (virtio-gpu's SET_SCANOUT_BLOB carries no modifier): only an
 * implicit import reads the layout, EGL_LINUX_DMA_BUF_EXT without the
 * modifier attributes, bound to a GL texture. An explicit modifier goes
 * with it. Without EGL (X11 with GLX) or when EGL refuses the buffer, it
 * is mapped and read as linear (right for QEMU's udmabuf and dumb
 * buffers), after one warning. */

#define EGL_NONE_ 0x3038
#define EGL_HEIGHT_ 0x3056
#define EGL_WIDTH_ 0x3057
#define EGL_EXTENSIONS_ 0x3055
#define EGL_LINUX_DMA_BUF_EXT_ 0x3270
#define EGL_LINUX_DRM_FOURCC_EXT_ 0x3271

/* EGL_DMA_BUF_PLANE<i>_FD_EXT, _OFFSET_EXT, _PITCH_EXT, _MODIFIER_LO, _HI */
static const int32_t egl_plane_attr[MAX_PLANES][5] = {
	{ 0x3272, 0x3273, 0x3274, 0x3443, 0x3444 },
	{ 0x3275, 0x3276, 0x3277, 0x3445, 0x3446 },
	{ 0x3278, 0x3279, 0x327A, 0x3447, 0x3448 },
	{ 0x3440, 0x3441, 0x3442, 0x3449, 0x344A },
};

static struct {
	bool tried, ok, warned;
	void *dpy;
	const char *(*QueryString)(void *dpy, int32_t name);
	void *(*CreateImageKHR)(void *dpy, void *ctx, uint32_t target, void *buf, const int32_t *attrs);
	uint32_t (*DestroyImageKHR)(void *dpy, void *img);
	int32_t (*GetError)(void);
} E;

static void egl_warn(const char *why)
{
	if (E.warned)
		return;
	E.warned = true;
	fprintf(stderr, "warning: GPU frames are read as linear and may look garbled · %s\n", why);
}

static bool egl_init(void)
{
	if (E.tried)
		return E.ok;
	E.tried = true;
#ifndef __linux__
	egl_warn("no dmabuf import here");
	return false;
#else
	E.dpy = SDL_EGL_GetCurrentDisplay();
	if (!E.dpy) {
		egl_warn("no EGL (GLX)");
		return false;
	}
#define L(f) (*(void **)&E.f = (void *)SDL_EGL_GetProcAddress("egl" #f), E.f != NULL)
	if (!(L(QueryString) && L(CreateImageKHR) && L(DestroyImageKHR) && L(GetError)) ||
		!GL.EGLImageTargetTexture2DOES) {
		egl_warn("EGL or GL lacks image import");
		return false;
	}
#undef L
	const char *ext = E.QueryString(E.dpy, EGL_EXTENSIONS_);
	if (!ext || !strstr(ext, "EGL_EXT_image_dma_buf_import")) {
		egl_warn("EGL lacks EGL_EXT_image_dma_buf_import");
		return false;
	}
	E.ok = true;
	return true;
#endif
}

static bool dmabuf_import(Dmabuf *d)
{
	if (V.soft)
		return false;
	if (!egl_init())
		return false;
	int32_t at[8 + 10 * MAX_PLANES + 1];
	int n = 0;
	at[n++] = EGL_WIDTH_;
	at[n++] = d->bw;
	at[n++] = EGL_HEIGHT_;
	at[n++] = d->bh;
	at[n++] = EGL_LINUX_DRM_FOURCC_EXT_;
	at[n++] = (int32_t)d->fourcc;
	for (int i = 0; i < d->planes; i++) {
		at[n++] = egl_plane_attr[i][0];
		at[n++] = d->fd[i < d->nfd ? i : 0];
		at[n++] = egl_plane_attr[i][1];
		at[n++] = (int32_t)d->offs[i];
		at[n++] = egl_plane_attr[i][2];
		at[n++] = (int32_t)d->strides[i];
		if (d->mod != DRM_MOD_INVALID) {
			at[n++] = egl_plane_attr[i][3];
			at[n++] = (int32_t)(d->mod & 0xffffffff);
			at[n++] = egl_plane_attr[i][4];
			at[n++] = (int32_t)(d->mod >> 32);
		}
	}
	at[n++] = EGL_NONE_;
	void *img = E.CreateImageKHR(E.dpy, NULL, EGL_LINUX_DMA_BUF_EXT_, NULL, at);
	if (!img) {
		char why[80];
		snprintf(why, sizeof(why), "EGL refused the buffer, error 0x%x", (unsigned)E.GetError());
		egl_warn(why);
		return false;
	}
	while (GL.GetError() != 0)
		;
	unsigned t = tex_new();
	GL.EGLImageTargetTexture2DOES(GL_TEXTURE_2D, img);
	unsigned gerr = GL.GetError();
	if (gerr) {
		tex_free(&t);
		E.DestroyImageKHR(E.dpy, img);
		char why[80];
		snprintf(why, sizeof(why), "GL refused the EGL image, error 0x%x", gerr);
		egl_warn(why);
		return false;
	}
	d->img = img;
	d->tex = t;
	return true;
}

/* The fallback: plane 0 mapped, the formats of a 2D scanout. */
static bool dmabuf_map(Dmabuf *d)
{
	uint32_t fmt;
	switch (d->fourcc) {
	case FOURCC('X', 'R', '2', '4'):
	case FOURCC('A', 'R', '2', '4'): fmt = PIXFMT(32, PT_ARGB, 0, 8, 8, 8); break;
	case FOURCC('X', 'B', '2', '4'):
	case FOURCC('A', 'B', '2', '4'): fmt = PIXFMT(32, PT_ABGR, 0, 8, 8, 8); break;
	default:
		if (!V.warned)
			fprintf(stderr, "warning: cannot show the GPU frame · format %.4s\n", (const char *)&d->fourcc);
		V.warned = true;
		return false;
	}
	size_t len = (size_t)d->offs[0] + (size_t)d->strides[0] * d->bh;
	struct stat st;
	if (fstat(d->fd[0], &st) < 0 || !map_fits(S_ISREG(st.st_mode), st.st_size, len)) {
		if (!V.warned)
			fprintf(stderr, "warning: cannot map the GPU frame · the buffer is shorter than %zu bytes\n", len);
		V.warned = true;
		return false;
	}
	void *base = mmap(NULL, len, PROT_READ, MAP_SHARED, d->fd[0], 0);
	if (base == MAP_FAILED) {
		if (!V.warned)
			fprintf(stderr, "warning: cannot map the GPU frame · %s\n", strerror(errno));
		V.warned = true;
		return false;
	}
	Surf *s = SDL_calloc(1, sizeof(Surf));
	s->base = base;
	s->len = len;
	s->off = d->offs[0];
	s->mapped = true;
	s->w = d->bw;
	s->h = d->bh;
	s->stride = d->strides[0];
	s->fmt = fmt;
	d->lin = s;
	return true;
}

static void cache_drop(Dmabuf *d)
{
	if (V.dmabuf == d) {
		V.dmabuf = NULL;
		V.kind = SRC_NONE;
	}
	tex_free(&d->tex);
	if (d->img)
		E.DestroyImageKHR(E.dpy, d->img);
	if (d->lin) {
		surf_clear(d->lin);
		SDL_free(d->lin);
	}
	for (int i = 0; i < d->nfd; i++)
		close(d->fd[i]);
	memset(d, 0, sizeof(*d));
}

static void cache_flush(void)
{
	for (int i = 0; i < CACHE_N; i++)
		if (cache[i].used_slot)
			cache_drop(&cache[i]);
}

static void maps_flush(void)
{
	for (int i = 0; i < MAPS_N; i++) {
		if (V.surf == &maps[i]) {
			V.surf = NULL;
			V.kind = SRC_NONE;
		}
		surf_clear(&maps[i]);
	}
}

/* ---- the frame ---- */

static void frame_changed(void)
{
	V.frame_seq++;
	V.redraw = true;
	if (V.dump)
		timer_once(T_DUMP, 200);
}

static void show_window(void);

static void cancel_black(void)
{
	timer_off(T_BLACK);
	V.disabled = false;
}

/* a new scanout: the old one goes */
static void new_frame(int kind)
{
	V.kind = kind;
	V.surf = NULL;
	V.dmabuf = NULL;
	V.warned = false;
	timer_off(T_DROP);
	cancel_black();
	S.scanouts++;
}

static void set_surf(Surf *s)
{
	V.surf = s;
	V.w = s->w;
	V.h = s->h;
	V.sx = V.sy = 0;
	V.bw = s->texw ? s->texw : (s->fmt >> 24) == 32 ? s->stride / 4 : s->w;
	V.bh = s->h;
	V.flip = false;
	frame_changed();
	show_window();
}

static void scanout_mem(Cmd *c)
{
	new_frame(SRC_SURF);
	cache_flush();
	surf_clear(&heap);
	S.copied += c->len;
	heap.base = SDL_malloc(c->len);
	if (!heap.base)
		return;
	memcpy(heap.base, c->data, c->len);
	heap.len = c->len;
	heap.w = c->w;
	heap.h = c->h;
	heap.stride = c->stride;
	heap.fmt = c->fmt;
	set_surf(&heap);
}

static void update_mem(Cmd *c)
{
	stat_update();
	S.copied += c->len;
	Surf *s = &heap;
	int bpp = (c->fmt >> 24) / 8;
	if (V.surf != s || !s->base || c->fmt != s->fmt || !rect_in(c->x, c->y, c->w, c->h, s->w, s->h))
		return;
	for (int r = 0; r < c->h; r++)
		memcpy(s->base + (size_t)(c->y + r) * s->stride + (size_t)c->x * bpp, c->data + (size_t)r * c->stride,
			(size_t)c->w * bpp);
	surf_damage(s, c->y, c->h);
	cancel_black();
	frame_changed();
}

/* A guest without a GPU flips between a few buffers, each a ScanoutMap of
 * its memfd: kept mapped, with its texture; its changes since its last
 * upload are all the rects since (UpdateMap goes to every map). */
static void scanout_map(Cmd *c)
{
	struct stat st;
	int fd = c->fd[0];
	new_frame(SRC_SURF);
	cache_flush();
	surf_clear(&heap);
	if (fstat(fd, &st) < 0)
		return;
	/* macOS's shared memory has no inode: never found again */
	bool keyed = st.st_ino != 0;
	for (int i = 0; keyed && i < MAPS_N; i++) {
		Surf *m = &maps[i];
		if (m->base && m->dev == st.st_dev && m->ino == st.st_ino && m->off == c->off && m->w == c->w &&
			m->h == c->h && m->stride == (int)c->stride && m->fmt == c->fmt) {
			m->used = ++maps_clock;
			set_surf(m);
			return;
		}
	}
	Surf *e = &maps[0];
	for (int i = 0; i < MAPS_N; i++) /* another size: the old buffers are gone */
		if (maps[i].base && (maps[i].w != c->w || maps[i].h != c->h || maps[i].fmt != c->fmt))
			surf_clear(&maps[i]);
	for (int i = 0; i < MAPS_N; i++) {
		if (!maps[i].base) {
			e = &maps[i];
			break;
		}
		if (maps[i].used < e->used)
			e = &maps[i];
	}
	surf_clear(e);
	size_t len = c->off + (size_t)c->stride * c->h;
	if (!map_fits(S_ISREG(st.st_mode), st.st_size, len)) {
		fprintf(stderr, "warning: cannot map the frame · the memory is shorter than %zu bytes\n", len);
		return;
	}
	void *base = mmap(NULL, len, PROT_READ, MAP_SHARED, fd, 0);
	if (base == MAP_FAILED) {
		fprintf(stderr, "warning: cannot map the frame · %s\n", strerror(errno));
		return;
	}
	e->base = base;
	e->len = len;
	e->mapped = true;
	e->off = c->off;
	e->w = c->w;
	e->h = c->h;
	e->stride = c->stride;
	e->fmt = c->fmt;
	e->dev = st.st_dev;
	e->ino = st.st_ino;
	e->used = ++maps_clock;
	set_surf(e);
}

static void update_map(Cmd *c)
{
	stat_update();
	if (S.debug)
		fprintf(stderr, "debug: update %d,%d %dx%d\n", c->x, c->y, c->w, c->h);
	for (int i = 0; i < MAPS_N; i++)
		surf_damage(&maps[i], c->y, c->h);
	if (V.kind == SRC_SURF && V.surf && V.surf != &heap) {
		cancel_black();
		frame_changed();
	}
}

static void scanout_dmabuf(Cmd *c)
{
	new_frame(SRC_DMABUF);
	maps_flush();
	surf_clear(&heap);
	V.kind = SRC_DMABUF;
	Dmabuf k = { .used_slot = true };
	bool keyed = true;
	for (int i = 0; i < c->nfd; i++) {
		struct stat st;
		if (fstat(c->fd[i], &st) < 0)
			keyed = false;
		k.dev[i] = st.st_dev;
		k.ino[i] = st.st_ino;
	}
	k.nfd = c->nfd;
	k.planes = c->planes;
	k.bw = c->bw;
	k.bh = c->bh;
	k.fourcc = c->fourcc;
	memcpy(k.offs, c->offs, sizeof(k.offs));
	memcpy(k.strides, c->strides, sizeof(k.strides));
	k.mod = c->mod;
	Dmabuf *hit = NULL;
	for (int i = 0; keyed && i < CACHE_N; i++) {
		Dmabuf *d = &cache[i];
		if (d->used_slot && d->nfd == k.nfd && d->planes == k.planes && d->bw == k.bw && d->bh == k.bh &&
			d->fourcc == k.fourcc && d->mod == k.mod && !memcmp(d->dev, k.dev, sizeof(k.dev)) &&
			!memcmp(d->ino, k.ino, sizeof(k.ino)) && !memcmp(d->offs, k.offs, sizeof(k.offs)) &&
			!memcmp(d->strides, k.strides, sizeof(k.strides))) {
			hit = d;
			break;
		}
	}
	V.w = c->w;
	V.h = c->h;
	V.sx = c->x;
	V.sy = c->y;
	V.bw = c->bw;
	V.bh = c->bh;
	/* QEMU's y0_top is in GL terms (its GTK UI flips when it is false):
	 * false is an ordinary top-down buffer, as virtio-gpu's. */
	V.flip = c->flag;
	if (hit) {
		hit->used = ++cache_clock;
		S.hits++;
		V.dmabuf = hit;
		if (hit->lin)
			surf_damage(hit->lin, 0, hit->bh);
		frame_changed();
		show_window();
		return;
	}
	Uint64 t0 = now_ns();
	Dmabuf *e = &cache[0];
	for (int i = 0; i < CACHE_N; i++) /* another size or format: the old buffers are gone */
		if (cache[i].used_slot && (cache[i].bw != k.bw || cache[i].bh != k.bh || cache[i].fourcc != k.fourcc ||
					  cache[i].mod != k.mod))
			cache_drop(&cache[i]);
	for (int i = 0; i < CACHE_N; i++) {
		if (!cache[i].used_slot) {
			e = &cache[i];
			break;
		}
		if (cache[i].used < e->used)
			e = &cache[i];
	}
	cache_drop(e);
	*e = k;
	memcpy(e->fd, c->fd, sizeof(int) * c->nfd);
	c->nfd = 0; /* the cache has them now */
	if (!keyed)
		memset(e->ino, 0xff, sizeof(e->ino)); /* never found again */
	e->used = ++cache_clock;
	if (!dmabuf_import(e))
		dmabuf_map(e);
	V.dmabuf = e;
	S.imports++;
	stat_add(ms_since(t0), &S.imp_sum, &S.imp_max);
	frame_changed();
	show_window();
}

static void answer(void *token, Uint64 t)
{
	S.answers++;
	stat_add(ms_since(t), &S.ans_sum, &S.ans_max);
	src->answer(token);
}

static void answer_pending(void)
{
	for (int i = 0; i < V.npending; i++)
		answer(V.pending[i], V.pending_t[i]);
	V.npending = 0;
	timer_off(T_PENDING);
}

static void update_dmabuf(Cmd *c)
{
	stat_update();
	Uint64 t = now_ns();
	if (V.kind == SRC_DMABUF && V.dmabuf) {
		timer_off(T_DROP);
		if (V.dmabuf->lin)
			surf_damage(V.dmabuf->lin, c->y, c->h);
		cancel_black();
		frame_changed();
	}
	/* A token: the source wants the answer after the paint (or 50 ms;
	 * VMCHAMP_GPUVIEW_ANSWER=paint); every late host paint then costs the
	 * guest a frame. */
	if (!c->token)
		return;
	if (V.npending == (int)SDL_arraysize(V.pending)) {
		answer(c->token, t);
		return;
	}
	V.pending[V.npending] = c->token;
	V.pending_t[V.npending++] = t;
	timer_once(T_PENDING, 50);
}

/* ---- the cursor ---- */

static void apply_cursor(void)
{
	if (!V.abs) {
		SDL_SetCursor(SDL_GetDefaultCursor());
		SDL_ShowCursor();
	} else if (!V.mouse_on || !V.cursor) {
		SDL_HideCursor();
	} else {
		SDL_SetCursor(V.cursor);
		SDL_ShowCursor();
	}
}

static void cursor_define(Cmd *c)
{
	SDL_free(V.cur_px);
	V.cur_px = SDL_malloc(c->len);
	if (!V.cur_px)
		return;
	memcpy(V.cur_px, c->data, c->len);
	V.cur_w = c->w;
	V.cur_h = c->h;
	V.hot_x = c->x;
	V.hot_y = c->y;
	V.cur_dirty = true;
	SDL_Surface *s = SDL_CreateSurfaceFrom(c->w, c->h, SDL_PIXELFORMAT_ARGB8888, V.cur_px, c->w * 4);
	if (s) {
		SDL_Cursor *cur = SDL_CreateColorCursor(s, c->x, c->y);
		SDL_DestroySurface(s);
		if (cur) {
			if (V.cursor)
				SDL_DestroyCursor(V.cursor);
			V.cursor = cur;
		}
	}
	V.mouse_on = true;
	apply_cursor();
	if (!V.abs)
		V.redraw = true;
}

/* ---- drawing ---- */

static void quad(float x0, float y0, float x1, float y1, float u0, float v0, float u1, float v1)
{
	/* window pixels -> clip space is done by the caller's viewport */
	const float p[] = { x0, y0, x1, y0, x0, y1, x1, y1 };
	const float t[] = { u0, v0, u1, v0, u0, v1, u1, v1 };
	GL.VertexAttribPointer(0, 2, GL_FLOAT, 0, 0, p);
	GL.VertexAttribPointer(1, 2, GL_FLOAT, 0, 0, t);
	GL.DrawArrays(GL_TRIANGLE_STRIP, 0, 4);
}

/* The current frame's texture up to date and bound, its matrix; false:
 * nothing to show. */
static bool frame_texture(float m[16], int *texw, int *texh)
{
	if (V.disabled)
		return false;
	Surf *s = NULL;
	if (V.kind == SRC_SURF)
		s = V.surf;
	else if (V.kind == SRC_DMABUF && V.dmabuf) {
		if (V.dmabuf->tex) {
			swizzle(m, 0, 1, 2);
			GL.BindTexture(GL_TEXTURE_2D, V.dmabuf->tex);
			*texw = V.bw;
			*texh = V.bh;
			return true;
		}
		s = V.dmabuf->lin;
	}
	if (!s || !surf_upload(s))
		return false;
	if ((s->fmt >> 24) == 32)
		fmt_matrix(s->fmt, m);
	else
		swizzle(m, 2, 1, 0);
	GL.BindTexture(GL_TEXTURE_2D, s->tex);
	*texw = s->texw;
	*texh = s->h;
	return true;
}

/* Draws the frame into the current framebuffer of fw x fh pixels, fitted
 * and centred. */
static bool draw_frame(int fw, int fh, bool fit)
{
	GL.Viewport(0, 0, fw, fh);
	GL.ClearColor(0, 0, 0, 1);
	GL.Clear(GL_COLOR_BUFFER_BIT);
	float m[16];
	int tw = 0, th = 0;
	if (V.w <= 0 || V.h <= 0 || fw <= 0 || fh <= 0 || !frame_texture(m, &tw, &th)) {
		if (V.kind != SRC_NONE)
			S.black++;
		return false;
	}
	double sc = fit ? MIN_((double)fw / V.w, (double)fh / V.h) : 1;
	double dw = V.w * sc, dh = V.h * sc;
	double ox = (fw - dw) / 2, oy = (fh - dh) / 2;
	if (fit) {
		V.scale = sc;
		V.ox = ox;
		V.oy = oy;
	}
	int filt = sc == 1.0 ? GL_NEAREST : GL_LINEAR;
	GL.TexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MIN_FILTER, filt);
	GL.TexParameteri(GL_TEXTURE_2D, GL_TEXTURE_MAG_FILTER, filt);
	GL.UniformMatrix4fv(GL.u_m, 1, 0, m);
	GL.Uniform1f(GL.u_alpha, 0);
	/* clip space: x -1..1 left to right, y 1..-1 top to bottom */
	float x0 = ox / fw * 2 - 1, x1 = (ox + dw) / fw * 2 - 1;
	float y0 = 1 - oy / fh * 2, y1 = 1 - (oy + dh) / fh * 2;
	float u0 = (float)V.sx / tw, u1 = (float)(V.sx + V.w) / tw;
	float v0 = (float)V.sy / th, v1 = (float)(V.sy + V.h) / th;
	if (V.flip) {
		float t = v0;
		v0 = v1;
		v1 = t;
	}
	quad(x0, y0, x1, y1, u0, v0, u1, v1);
	/* A relative mouse: the guest pointer drawn here (MouseSet). */
	if (fit && !V.abs && V.mouse_on && V.cur_px) {
		if (!V.cur_tex || V.cur_dirty) {
			tex_free(&V.cur_tex);
			V.cur_tex = tex_new();
			GL.TexImage2D(GL_TEXTURE_2D, 0, GL_RGBA, V.cur_w, V.cur_h, 0, GL_RGBA, GL_UNSIGNED_BYTE, V.cur_px);
			V.cur_dirty = false;
		}
		GL.BindTexture(GL_TEXTURE_2D, V.cur_tex);
		swizzle(m, 2, 1, 0);
		GL.UniformMatrix4fv(GL.u_m, 1, 0, m);
		GL.Uniform1f(GL.u_alpha, 1);
		GL.Enable(GL_BLEND);
		GL.BlendFunc(GL_SRC_ALPHA, GL_ONE_MINUS_SRC_ALPHA);
		double cx = ox + (V.mouse_x - V.hot_x) * sc, cy = oy + (V.mouse_y - V.hot_y) * sc;
		quad(cx / fw * 2 - 1, 1 - cy / fh * 2, (cx + V.cur_w * sc) / fw * 2 - 1, 1 - (cy + V.cur_h * sc) / fh * 2, 0,
			0, 1, 1);
		GL.Disable(GL_BLEND);
	}
	return true;
}

/* ---- drawing without OpenGL (no real GPU on the host) ----
 *
 * Mesa's software GL (llvmpipe) draws the whole window for every frame,
 * and the host's compositor copies all of it: most of the viewer's CPU
 * on a host without GPU. Here the frame goes into SDL's window surface
 * (X11: XShm) and only the rows that changed are copied and shown; at
 * scale 1 (the guest follows the window's size) that is the guest's
 * damage, not the window. Scaled, the whole frame. Wayland has no such
 * surface in SDL: there wlshm.c gives a buffer of the window's size and
 * shows the rects, one frame per frame callback of the compositor. */

static SDL_PixelFormat sdl_fmt(uint32_t fmt)
{
	if (fmt == PIX_R5G6B5)
		return SDL_PIXELFORMAT_RGB565;
	if (fmt == PIXFMT(24, PT_ARGB, 0, 8, 8, 8))
		return SDL_PIXELFORMAT_BGR24; /* bytes B G R */
	if (fmt == PIXFMT(24, PT_ABGR, 0, 8, 8, 8))
		return SDL_PIXELFORMAT_RGB24;
	float m[16];
	if (!fmt_matrix(fmt, m))
		return SDL_PIXELFORMAT_UNKNOWN;
	switch ((fmt >> 16) & 0xff) {
	case PT_ARGB: return SDL_PIXELFORMAT_XRGB8888;
	case PT_ABGR: return SDL_PIXELFORMAT_XBGR8888;
	case PT_BGRA: return SDL_PIXELFORMAT_BGRX8888;
	case PT_RGBA: return SDL_PIXELFORMAT_RGBX8888;
	}
	return SDL_PIXELFORMAT_UNKNOWN;
}

/* The frame in memory now; NULL: black. */
static Surf *frame_surf(void)
{
	if (V.disabled)
		return NULL;
	if (V.kind == SRC_SURF)
		return V.surf;
	if (V.kind == SRC_DMABUF && V.dmabuf)
		return V.dmabuf->lin;
	return NULL;
}

/* Frame rows [y0, y1) into the window surface at (ox, oy + y0), scale 1. */
static void soft_rows(const Surf *s, SDL_PixelFormat sf, SDL_Surface *ws, int ox, int oy, int y0, int y1)
{
	int bpp = (s->fmt >> 24) / 8, wbpp = SDL_BYTESPERPIXEL(ws->format);
	const uint8_t *src = s->base + s->off + (size_t)V.sx * bpp;
	uint8_t *dst = (uint8_t *)ws->pixels + (size_t)ox * wbpp;
	if (!V.flip) {
		SDL_ConvertPixels(V.w, y1 - y0, sf, src + (size_t)(V.sy + y0) * s->stride, s->stride, ws->format,
			dst + (size_t)(oy + y0) * ws->pitch, ws->pitch);
	} else {
		for (int y = y0; y < y1; y++)
			SDL_ConvertPixels(V.w, 1, sf, src + (size_t)(V.sy + V.h - 1 - y) * s->stride, s->stride,
				ws->format, dst + (size_t)(oy + y) * ws->pitch, ws->pitch);
	}
	S.up_mib += (double)V.w * wbpp * (y1 - y0) / 1048576.0;
}

static void soft_cursor(SDL_Surface *ws, double sc, SDL_Rect *r)
{
	SDL_Surface *c = SDL_CreateSurfaceFrom(V.cur_w, V.cur_h, SDL_PIXELFORMAT_ARGB8888, V.cur_px, V.cur_w * 4);
	if (!c)
		return;
	SDL_SetSurfaceBlendMode(c, SDL_BLENDMODE_BLEND);
	*r = (SDL_Rect){ (int)(V.ox + (V.mouse_x - V.hot_x) * sc), (int)(V.oy + (V.mouse_y - V.hot_y) * sc),
		(int)(V.cur_w * sc + 0.5), (int)(V.cur_h * sc + 0.5) };
	if (sc == 1.0)
		SDL_BlitSurface(c, NULL, ws, r);
	else
		SDL_BlitSurfaceScaled(c, NULL, ws, r, SDL_SCALEMODE_LINEAR);
	SDL_DestroySurface(c);
	SDL_GetRectIntersection(r, &(SDL_Rect){ 0, 0, ws->w, ws->h }, r);
}

/* The window's pixels to draw into: SDL's window surface (X11) or our
 * next buffer (Wayland; *full: it holds nothing yet). NULL: not now. */
static SDL_Surface *soft_target(bool *full)
{
	*full = false;
	if (V.wls) {
		int pw = 0, ph = 0;
		SDL_GetWindowSizeInPixels(V.win, &pw, &ph);
		if (pw <= 0 || ph <= 0)
			return NULL;
		SDL_Surface *ws = wls_begin(pw, ph, full);
		if (!ws)
			V.redraw = true; /* again when a buffer comes back */
		return ws;
	}
	SDL_Surface *ws = SDL_GetWindowSurface(V.win);
	if (!ws) {
		if (!V.warned)
			fprintf(stderr, "warning: no window surface · %s\n", SDL_GetError());
		V.warned = true;
		return NULL;
	}
	if (ws != V.ws) {
		V.ws = ws;
		*full = true;
	}
	return ws;
}

/* Shows rects r of the target (n 0: nothing changed). */
static void soft_show(SDL_Surface *ws, const SDL_Rect *r, int n)
{
	if (V.wls) {
		int lw = 0, lh = 0;
		SDL_GetWindowSize(V.win, &lw, &lh);
		wls_end(r, n, lw, lh);
	} else if (n) {
		SDL_UpdateWindowSurfaceRects(V.win, r, n);
	}
	(void)ws;
}

static void soft_render(void)
{
	bool full;
	SDL_Surface *ws = soft_target(&full);
	if (!ws)
		return;
	if (full)
		V.soft_full = true;
	Surf *s = frame_surf();
	SDL_PixelFormat sf = s && s->base ? sdl_fmt(s->fmt) : SDL_PIXELFORMAT_UNKNOWN;
	if (sf == SDL_PIXELFORMAT_UNKNOWN || V.w <= 0 || V.h <= 0 || !rect_in(V.sx, V.sy, V.w, V.h, s->w, s->h)) {
		if (s && s->base && !V.warned && V.w > 0) {
			fprintf(stderr, "warning: cannot show the frame · pixel format 0x%08x, %dx%d stride %d\n", s->fmt,
				s->w, s->h, s->stride);
			V.warned = true;
		}
		if (V.kind != SRC_NONE)
			S.black++;
		SDL_FillSurfaceRect(ws, NULL, 0);
		soft_show(ws, &(SDL_Rect){ 0, 0, ws->w, ws->h }, 1);
		V.soft_full = true;
		V.cur_drawn = false;
		return;
	}
	double sc = MIN_((double)ws->w / V.w, (double)ws->h / V.h);
	double dw = V.w * sc, dh = V.h * sc;
	int ox = (int)((ws->w - dw) / 2), oy = (int)((ws->h - dh) / 2);
	if (sc != V.scale || ox != (int)V.ox || oy != (int)V.oy || V.soft_w != V.w || V.soft_h != V.h)
		V.soft_full = true;
	V.scale = sc;
	V.ox = ox;
	V.oy = oy;
	V.soft_w = V.w;
	V.soft_h = V.h;
	SDL_Rect rects[DAMAGE_N + 4];
	int n = 0;
	bool cursor = !V.abs && V.mouse_on && V.cur_px;
	if (V.soft_full || !s->uploaded || sc != 1.0) {
		if (ox > 0 || oy > 0)
			SDL_FillSurfaceRect(ws, NULL, 0);
		if (sc == 1.0) {
			soft_rows(s, sf, ws, ox, oy, 0, V.h);
		} else { /* scaled: the whole frame (a flipped one is not turned here) */
			SDL_Surface *f = SDL_CreateSurfaceFrom(s->w, s->h, sf, s->base + s->off, s->stride);
			if (f) {
				SDL_BlitSurfaceScaled(f, &(SDL_Rect){ V.sx, V.sy, V.w, V.h }, ws,
					&(SDL_Rect){ ox, oy, (int)(dw + 0.5), (int)(dh + 0.5) }, SDL_SCALEMODE_LINEAR);
				SDL_DestroySurface(f);
			}
			S.up_mib += (double)ws->w * ws->h * 4 / 1048576.0;
		}
		rects[n++] = (SDL_Rect){ 0, 0, ws->w, ws->h };
		S.imports++;
	} else {
		/* the rows under the pointer: drawn over, now and before */
		if (V.cur_drawn)
			surf_damage(s, V.cur_rect.y - oy, V.cur_rect.h);
		if (cursor)
			surf_damage(s, V.mouse_y - V.hot_y, V.cur_h);
		for (int i = 0; i < s->nb; i++) {
			int y0 = CLAMP_(s->b0[i], 0, V.h), y1 = CLAMP_(s->b1[i], 0, V.h);
			if (V.sy || V.flip) { /* bands are buffer rows */
				y0 = 0;
				y1 = V.h;
			}
			if (y0 >= y1)
				continue;
			soft_rows(s, sf, ws, ox, oy, y0, y1);
			rects[n++] = (SDL_Rect){ ox, oy + y0, V.w, y1 - y0 };
			if (y1 - y0 == V.h)
				break;
		}
		if (n)
			S.partial++;
		else
			S.hits++;
	}
	s->nb = 0;
	s->uploaded = true;
	V.soft_full = false;
	V.cur_drawn = false;
	if (cursor) {
		soft_cursor(ws, sc, &V.cur_rect);
		V.cur_drawn = true;
	}
	soft_show(ws, rects, n);
}

static void render(void)
{
	V.redraw = false;
	if (!V.shown)
		return;
	if (V.soft) {
		soft_render();
	} else {
		int fw = 0, fh = 0;
		SDL_GetWindowSizeInPixels(V.win, &fw, &fh);
		draw_frame(fw, fh, true);
		SDL_GL_SwapWindow(V.win);
	}
	if (V.drawn_seq != V.frame_seq) {
		V.drawn_seq = V.frame_seq;
		S.painted++;
	}
	if (V.npending)
		answer_pending();
}

/* ---- --dump-frame: the frame at its size as PNG ---- */

static uint32_t crc_table[256];

static uint32_t crc32_(uint32_t c, const uint8_t *p, size_t n)
{
	if (!crc_table[1])
		for (uint32_t i = 0; i < 256; i++) {
			uint32_t v = i;
			for (int k = 0; k < 8; k++)
				v = v & 1 ? 0xedb88320 ^ (v >> 1) : v >> 1;
			crc_table[i] = v;
		}
	c = ~c;
	while (n--)
		c = crc_table[(c ^ *p++) & 0xff] ^ (c >> 8);
	return ~c;
}

static void be32(uint8_t *p, uint32_t v)
{
	p[0] = v >> 24;
	p[1] = v >> 16;
	p[2] = v >> 8;
	p[3] = v;
}

static void png_chunk(FILE *f, const char *type, const uint8_t *data, uint32_t n)
{
	uint8_t h[8];
	be32(h, n);
	memcpy(h + 4, type, 4);
	fwrite(h, 1, 8, f);
	if (n)
		fwrite(data, 1, n, f);
	uint32_t c = crc32_(crc32_(0, (const uint8_t *)type, 4), data, n);
	be32(h, c);
	fwrite(h, 1, 4, f);
}

/* RGB rows, uncompressed (stored deflate blocks): only for tests. up: rgba
 * holds the rows bottom-up (GL, a flipped scanout), else top-down. */
static bool png_write(const char *path, const uint8_t *rgba, int w, int h, bool up)
{
	FILE *f = fopen(path, "wb");
	if (!f)
		return false;
	size_t row = (size_t)w * 3 + 1, raw = row * h;
	size_t nblk = (raw + 65534) / 65535;
	size_t zlen = 2 + raw + nblk * 5 + 4;
	uint8_t *z = SDL_malloc(zlen), *r = SDL_malloc(raw);
	if (!z || !r) {
		SDL_free(z);
		SDL_free(r);
		fclose(f);
		return false;
	}
	for (int y = 0; y < h; y++) {
		uint8_t *d = r + row * y;
		const uint8_t *s = rgba + (size_t)(up ? h - 1 - y : y) * w * 4;
		d[0] = 0;
		for (int x = 0; x < w; x++)
			memcpy(d + 1 + 3 * x, s + 4 * x, 3);
	}
	size_t o = 0;
	z[o++] = 0x78;
	z[o++] = 0x01;
	uint32_t a = 1, b = 0;
	for (size_t i = 0; i < raw; i += 65535) {
		size_t n = MIN_(raw - i, 65535);
		z[o++] = i + n == raw;
		z[o++] = n & 0xff;
		z[o++] = n >> 8;
		z[o++] = ~n & 0xff;
		z[o++] = (~n >> 8) & 0xff;
		memcpy(z + o, r + i, n);
		o += n;
	}
	for (size_t i = 0; i < raw; i++) {
		a = (a + r[i]) % 65521;
		b = (b + a) % 65521;
	}
	be32(z + o, (b << 16) | a);
	o += 4;
	static const uint8_t sig[8] = { 0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n' };
	fwrite(sig, 1, 8, f);
	uint8_t ihdr[13];
	be32(ihdr, w);
	be32(ihdr + 4, h);
	ihdr[8] = 8;  /* bit depth */
	ihdr[9] = 2;  /* RGB */
	ihdr[10] = 0; /* deflate */
	ihdr[11] = 0;
	ihdr[12] = 0;
	png_chunk(f, "IHDR", ihdr, 13);
	png_chunk(f, "IDAT", z, (uint32_t)o);
	png_chunk(f, "IEND", NULL, 0);
	SDL_free(z);
	SDL_free(r);
	return fclose(f) == 0;
}

static void dump_soft(void)
{
	Surf *s = frame_surf();
	SDL_PixelFormat sf = s && s->base ? sdl_fmt(s->fmt) : SDL_PIXELFORMAT_UNKNOWN;
	if (sf == SDL_PIXELFORMAT_UNKNOWN || V.w <= 0 || V.h <= 0 || !rect_in(V.sx, V.sy, V.w, V.h, s->w, s->h))
		return;
	uint8_t *px = SDL_malloc((size_t)V.w * V.h * 4);
	if (!px)
		return;
	/* ABGR8888: the bytes R G B A */
	SDL_ConvertPixels(V.w, V.h, sf, s->base + s->off + (size_t)V.sy * s->stride + (size_t)V.sx * ((s->fmt >> 24) / 8),
		s->stride, SDL_PIXELFORMAT_ABGR8888, px, V.w * 4);
	char tmpname[PATH_MAX];
	snprintf(tmpname, sizeof(tmpname), "%s.tmp", V.dump);
	/* the buffer's own row order: bottom-up only for a flipped scanout */
	if (png_write(tmpname, px, V.w, V.h, V.flip))
		rename(tmpname, V.dump);
	SDL_free(px);
}

static void dump_now(void)
{
	if (V.w <= 0 || V.h <= 0 || V.disabled || V.kind == SRC_NONE)
		return;
	if (V.soft) {
		dump_soft();
		return;
	}
	unsigned t = tex_new(), fb = 0;
	GL.TexImage2D(GL_TEXTURE_2D, 0, GL_RGBA, V.w, V.h, 0, GL_RGBA, GL_UNSIGNED_BYTE, NULL);
	GL.GenFramebuffers(1, &fb);
	GL.BindFramebuffer(GL_FRAMEBUFFER, fb);
	GL.FramebufferTexture2D(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_TEXTURE_2D, t, 0);
	uint8_t *px = NULL;
	if (GL.CheckFramebufferStatus(GL_FRAMEBUFFER) == GL_FRAMEBUFFER_COMPLETE && draw_frame(V.w, V.h, false)) {
		px = SDL_malloc((size_t)V.w * V.h * 4);
		if (px)
			GL.ReadPixels(0, 0, V.w, V.h, GL_RGBA, GL_UNSIGNED_BYTE, px);
	}
	GL.BindFramebuffer(GL_FRAMEBUFFER, 0);
	GL.DeleteFramebuffers(1, &fb);
	tex_free(&t);
	if (px) {
		char tmpname[PATH_MAX];
		snprintf(tmpname, sizeof(tmpname), "%s.tmp", V.dump);
		if (png_write(tmpname, px, V.w, V.h, true)) /* GL rows are bottom-up */
			rename(tmpname, V.dump);
		SDL_free(px);
	}
	V.redraw = true; /* the window's framebuffer is bound again */
}

/* ---- window, monitor ---- */

static void send_refresh(void)
{
	SDL_DisplayID d = SDL_GetDisplayForWindow(V.win);
	const SDL_DisplayMode *m = d ? SDL_GetCurrentDisplayMode(d) : NULL;
	int mhz = 0;
	if (m && m->refresh_rate_numerator > 0 && m->refresh_rate_denominator > 0)
		mhz = (int)((Sint64)m->refresh_rate_numerator * 1000 / m->refresh_rate_denominator);
	else if (m && m->refresh_rate > 0)
		mhz = (int)(m->refresh_rate * 1000 + 0.5f);
	V.refresh_mhz = mhz;
	if (mhz > 0 && mhz != V.sent_mhz) {
		V.sent_mhz = mhz;
		src->refresh(mhz);
	}
}

/* The guest adapts its resolution to the window, once the size settles. */
static void send_ui_info(void)
{
	send_refresh();
	int pw = 0, ph = 0, lw = 0, lh = 0;
	SDL_GetWindowSizeInPixels(V.win, &pw, &ph);
	SDL_GetWindowSize(V.win, &lw, &lh);
#ifdef __APPLE__
	/* points: a guest mode of the logical size (see the top) */
	pw = lw;
	ph = lh;
#endif
	if (pw <= 0 || ph <= 0 || (pw == V.ui_w && ph == V.ui_h))
		return;
	/* A window opened at the guest size asks for nothing (it would make
	 * a boot console's 640x480 the guest's preferred mode). */
	if (!V.ui_w && pw == V.w && ph == V.h) {
		V.ui_w = pw;
		V.ui_h = ph;
		return;
	}
	V.ui_w = pw;
	V.ui_h = ph;
	/* millimetres at 96 dpi of the logical size (SDL knows no monitor
	 * millimetres) */
	src->ui_info(pw, ph, (int)(lw * 25.4 / 96 + 0.5), (int)(lh * 25.4 / 96 + 0.5));
}

/* The window opens at the guest size: at the first frame or after 1 s. */
static void show_window(void)
{
	if (V.shown)
		return;
	V.shown = true;
	timer_off(T_SHOW);
	if (V.w > 0 && V.h > 0) {
#ifdef __APPLE__
		float d = 1; /* a guest pixel is a point (see the top) */
#else
		float d = SDL_GetWindowPixelDensity(V.win);
#endif
		if (d <= 0)
			d = 1;
		SDL_SetWindowSize(V.win, (int)(V.w / d + 0.5f), (int)(V.h / d + 0.5f));
	}
	SDL_ShowWindow(V.win);
	V.redraw = true;
	send_refresh();
}

/* ---- keyboard, mouse ---- */

static void key(unsigned evdev, uint32_t keysym, bool down)
{
	if (evdev >= sizeof(V.keys) * 8)
		return;
	bool was = (V.keys[evdev / 8] >> (evdev % 8)) & 1;
	if (!down && !was)
		return;
	if (down)
		V.keys[evdev / 8] |= 1 << (evdev % 8), V.syms[evdev] = keysym;
	else
		V.keys[evdev / 8] &= ~(1 << (evdev % 8));
	/* released as what it was pressed as, whatever Shift does meanwhile */
	src->key(evdev, V.syms[evdev], down);
}

static void button(int b, bool down)
{
	if (b < 0 || b >= BTN_N || V.buttons[b] == down)
		return;
	V.buttons[b] = down;
	src->button(b, down);
}

static void wheel(int b)
{
	src->button(b, true);
	src->button(b, false);
}

static Repeat RP; /* the held key that repeats */

static void release_all(void)
{
	RP.evdev = 0;
	for (unsigned k = 0; k < sizeof(V.keys) * 8; k++)
		if (V.keys[k / 8] & (1 << (k % 8)))
			key(k, 0, false);
	for (int b = 0; b < BTN_N; b++)
		button(b, false);
}

/* The Linux key code of a key event: SDL's raw code is the evdev code on
 * Wayland and the X11 key code (evdev + 8) on X11. On macOS it is a Mac
 * key code: the scancode (a USB usage) is mapped instead. */
static unsigned evdev_of(const SDL_KeyboardEvent *k)
{
#ifdef __APPLE__
	return (unsigned)k->scancode < SDL_arraysize(evdev_from_scancode) ? evdev_from_scancode[k->scancode] : 0;
#endif
	if (V.wayland)
		return k->raw;
	return k->raw >= 8 ? k->raw - 8u : 0;
}

/* The right Alt key: on a Mac it is Option, which types the third level
 * (ISO_Level3_Shift); SDL calls it Alt there whatever the layout. */
#ifdef __APPLE__
#define KEYSYM_RALT 0xfe03
#else
#define KEYSYM_RALT 0xffea
#endif

/* The X11 keysym of an SDL key code (what the host's layout gives), for
 * VNC servers without QEMU's key events; 0 none. */
static uint32_t keysym_of(SDL_Keycode k)
{
	static const struct {
		SDL_Keycode k;
		uint16_t s;
	} t[] = {
		{ SDLK_RETURN, 0xff0d }, { SDLK_ESCAPE, 0xff1b }, { SDLK_BACKSPACE, 0xff08 }, { SDLK_TAB, 0xff09 },
		{ SDLK_DELETE, 0xffff }, { SDLK_LEFT, 0xff51 }, { SDLK_UP, 0xff52 }, { SDLK_RIGHT, 0xff53 },
		{ SDLK_DOWN, 0xff54 }, { SDLK_HOME, 0xff50 }, { SDLK_END, 0xff57 }, { SDLK_PAGEUP, 0xff55 },
		{ SDLK_PAGEDOWN, 0xff56 }, { SDLK_INSERT, 0xff63 }, { SDLK_CAPSLOCK, 0xffe5 }, { SDLK_LCTRL, 0xffe3 },
		{ SDLK_RCTRL, 0xffe4 }, { SDLK_LSHIFT, 0xffe1 }, { SDLK_RSHIFT, 0xffe2 }, { SDLK_LALT, 0xffe9 },
		{ SDLK_RALT, KEYSYM_RALT }, { SDLK_LGUI, 0xffeb }, { SDLK_RGUI, 0xffec }, { SDLK_MODE, 0xfe03 },
		{ SDLK_PRINTSCREEN, 0xff61 }, { SDLK_SCROLLLOCK, 0xff14 }, { SDLK_PAUSE, 0xff13 },
		{ SDLK_NUMLOCKCLEAR, 0xff7f }, { SDLK_APPLICATION, 0xff67 }, { SDLK_KP_DIVIDE, 0xffaf },
		{ SDLK_KP_MULTIPLY, 0xffaa }, { SDLK_KP_MINUS, 0xffad }, { SDLK_KP_PLUS, 0xffab }, { SDLK_KP_ENTER, 0xff8d },
		{ SDLK_KP_PERIOD, 0xffae }, { SDLK_KP_0, 0xffb0 }, { SDLK_KP_1, 0xffb1 }, { SDLK_KP_2, 0xffb2 },
		{ SDLK_KP_3, 0xffb3 }, { SDLK_KP_4, 0xffb4 }, { SDLK_KP_5, 0xffb5 }, { SDLK_KP_6, 0xffb6 },
		{ SDLK_KP_7, 0xffb7 }, { SDLK_KP_8, 0xffb8 }, { SDLK_KP_9, 0xffb9 },
	};
	for (size_t i = 0; i < SDL_arraysize(t); i++)
		if (t[i].k == k)
			return t[i].s;
	if (k >= SDLK_F1 && k <= SDLK_F12)
		return 0xffbe + (k - SDLK_F1);
	if (k >= SDLK_F13 && k <= SDLK_F24)
		return 0xffca + (k - SDLK_F13);
	if (k & SDLK_SCANCODE_MASK)
		return 0;
	/* a character: Latin-1 as itself, the rest as Unicode keysyms */
	if ((k >= 0x20 && k <= 0x7e) || (k >= 0xa0 && k <= 0xff))
		return k;
	if (k > 0xff && k <= 0x10ffff)
		return 0x01000000 | k;
	return 0;
}

#ifndef __APPLE__
/* The keysym of a dead key (hostkeys.h), 0: it is none. SDL has no key code
 * for it. */
static uint32_t dead_key(const SDL_KeyboardEvent *k)
{
	unsigned m = (k->mod & SDL_KMOD_SHIFT ? HK_SHIFT : 0) | (k->mod & SDL_KMOD_CAPS ? HK_CAPS : 0) |
		(k->mod & SDL_KMOD_MODE ? HK_LEVEL3 : 0) | (k->mod & SDL_KMOD_LEVEL5 ? HK_LEVEL5 : 0);
	if (V.wayland)
		return hk_dead_wayland(k->raw, m);
	return hk_dead_x11(SDL_GetPointerProperty(SDL_GetWindowProperties(V.win), SDL_PROP_WINDOW_X11_DISPLAY_POINTER,
		NULL), k->raw, m);
}
#endif

/* The keysym of a key event with the modifiers that are down: Shift+7 is
 * "/" on a German host. Xvnc goes by it, not by the key's position: a "7"
 * with Shift down gives a 7 (it lifts Shift for it). Ctrl, Alt and Cmd
 * change nothing; on a Mac only the right Option key picks a character. A
 * dead key is its dead keysym: the machine composes the character. */
static uint32_t keysym_event(const SDL_KeyboardEvent *k)
{
	uint32_t s = keysym_of(k->key), m = 0;
	if (s >= 0xfe00 && s <= 0xffff)
		return s; /* no character */
#ifdef __APPLE__
	bool dead = false;
	uint32_t ch = mac_char(k->raw, k->mod & SDL_KMOD_SHIFT, k->mod & SDL_KMOD_CAPS, k->mod & SDL_KMOD_RALT, &dead);
	m = dead ? ck_dead(ch) : 0;
	if (!m)
		m = keysym_of(ch);
#else
	m = keysym_of(SDL_GetKeyFromScancode(k->scancode,
		k->mod & (SDL_KMOD_SHIFT | SDL_KMOD_CAPS | SDL_KMOD_MODE | SDL_KMOD_LEVEL5), false));
	if (!m && k->down)
		m = dead_key(k);
#endif
	return m ? m : s;
}

/* window pixels of an SDL position */
static void to_pixels(float x, float y, double *px, double *py)
{
	float d = SDL_GetWindowPixelDensity(V.win);
	if (d <= 0)
		d = 1;
	*px = x * d;
	*py = y * d;
}

static void on_motion(const SDL_MouseMotionEvent *e)
{
	if (V.w <= 0 || V.h <= 0 || V.scale <= 0)
		return;
	if (V.abs) {
		double x, y;
		to_pixels(e->x, e->y, &x, &y);
		int gx = (int)CLAMP_((x - V.ox) / V.scale, 0, V.w - 1), gy = (int)CLAMP_((y - V.oy) / V.scale, 0, V.h - 1);
		if (gx == V.last_abs_x && gy == V.last_abs_y)
			return;
		V.last_abs_x = gx;
		V.last_abs_y = gy;
		src->abs(gx, gy);
		return;
	}
	/* Relative: the motion in guest pixels, while the pointer is in the
	 * window (no pointer lock). */
	double dx, dy;
	to_pixels(e->xrel, e->yrel, &dx, &dy);
	V.acc_x += dx / V.scale;
	V.acc_y += dy / V.scale;
	int ix = (int)V.acc_x, iy = (int)V.acc_y;
	if (ix || iy) {
		V.acc_x -= ix;
		V.acc_y -= iy;
		src->rel(ix, iy);
	}
}

static void set_abs(bool abs)
{
	V.abs = abs;
	V.last_abs_x = -1;
	apply_cursor();
	V.redraw = true;
}

/* ---- paste: the host's clipboard into the guest ----
 *
 * Only on a paste key (Ctrl+V, Ctrl+Shift+V, Shift+Insert; Cmd+V on
 * macOS) in this
 * window, which has the keyboard then: the host's clipboard text goes to
 * the guest's clipboard first (the --clip channel, or the --paste
 * command, vmchamp's: over ssh into Plasma's Klipper; neither with
 * clipboard=no; or the source's
 * own way), then the key. Nothing goes in the background. Keys typed
 * meanwhile wait, in order. The same text again is not sent again: what
 * the guest copied itself in between then stays its paste. */

#define PASTE_MAX (1 << 20) /* bytes; vmchamp's helper refuses more too */
#define PASTE_WAIT 5000     /* ms: then the key goes on without the text */

static const char **paste_argv; /* NULL: no paste from the host */
static char *paste_last;        /* the text the guest got last */
static unsigned paste_gen;      /* the paste in flight; 0 none */
static struct {
	unsigned evdev;
	uint32_t keysym;
	bool down;
} paste_q[64];
static int paste_n;

typedef struct {
	unsigned gen;
	char *text;
	bool ok;
	char *err;
} PasteJob;

/* ---- the clipboard channel: --clip ARG... ----
 *
 * A command (vmchamp internal desktop-clip) that runs as long as the
 * window, ClipFrames on its stdin and stdout (internal/guest/clipwire.go:
 * a kind byte, a 32-bit id and length, big endian, then the text). A
 * paste goes in as 'P' with the paste's number and the guest answers 'K'
 * (in its clipboard) or 'E' (why not); what a program in the guest
 * copies comes out as 'C'. One thread reads, a writer thread per paste. */

extern char **environ;

#define CLIP_HDR 9

static const char **clip_argv; /* NULL: no channel */
static int clip_in = -1, clip_out = -1; /* the command's stdin and stdout */
static pid_t clip_pid;
static bool clip_on;           /* it runs (core's) */
static SDL_Mutex *clip_wlock;  /* one writer at a time */
static char *clip_text;        /* the paste in flight there and its number */
static unsigned clip_gen;

typedef struct {
	unsigned gen;
	char *text;
} ClipJob;

static bool io_all(int fd, void *p, size_t n, bool wr)
{
	uint8_t *b = p;
	while (n) {
		ssize_t r = wr ? write(fd, b, n) : read(fd, b, n);
		if (r < 0 && errno == EINTR)
			continue;
		if (r <= 0)
			return false;
		b += r;
		n -= (size_t)r;
	}
	return true;
}

static uint32_t get_be32(const uint8_t *b)
{
	return (uint32_t)b[0] << 24 | (uint32_t)b[1] << 16 | (uint32_t)b[2] << 8 | b[3];
}

/* The answer to paste gen for the core; err NULL: in the guest's
 * clipboard. */
static void clip_post_ack(unsigned gen, const char *err)
{
	SDL_Event e = { .type = ev_clip_ack };
	e.user.code = (Sint32)gen;
	e.user.data1 = err ? SDL_strdup(err) : NULL;
	SDL_PushEvent(&e);
}

static int clip_writer(void *d)
{
	ClipJob *j = d;
	size_t n = strlen(j->text);
	uint8_t h[CLIP_HDR] = { 'P' };
	be32(h + 1, j->gen);
	be32(h + 5, (uint32_t)n);
	SDL_LockMutex(clip_wlock);
	bool ok = io_all(clip_in, h, CLIP_HDR, true) && io_all(clip_in, j->text, n, true);
	SDL_UnlockMutex(clip_wlock);
	if (!ok)
		clip_post_ack(j->gen, "the clipboard channel ended");
	SDL_free(j->text);
	SDL_free(j);
	return 0;
}

static int clip_reader(void *d)
{
	for (;;) {
		uint8_t h[CLIP_HDR];
		if (!io_all(clip_out, h, CLIP_HDR, false))
			break;
		uint32_t id = get_be32(h + 1), n = get_be32(h + 5);
		if (n > PASTE_MAX) {
			fprintf(stderr, "warning: clipboard: a frame of %u bytes, at most %d\n", n, PASTE_MAX);
			break;
		}
		char *b = SDL_malloc((size_t)n + 1);
		if (!b || !io_all(clip_out, b, n, false)) {
			SDL_free(b);
			break;
		}
		b[n] = 0;
		bool bad = false;
		switch (h[0]) {
		case 'K': clip_post_ack(id, NULL); break;
		case 'E': clip_post_ack(id, *b ? b : "refused"); break;
		case 'C':
			/* text only: no NUL inside */
			if (n && strlen(b) == n) {
				Cmd *c = view_cmd(C_CLIPBOARD, n);
				memcpy(c->data, b, n);
				view_post(c);
			}
			break;
		default: bad = true;
		}
		SDL_free(b);
		if (bad)
			break;
	}
	SDL_Event e = { .type = ev_clip_end };
	SDL_PushEvent(&e);
	return 0;
}

/* Starts the --clip command, its stdin and stdout ours. */
static void clip_start(void)
{
	int in[2] = { -1, -1 }, out[2] = { -1, -1 };
	if (pipe(in) < 0 || pipe(out) < 0) {
		fprintf(stderr, "warning: clipboard: %s\n", strerror(errno));
		return;
	}
	/* our ends stay out of other children */
	fcntl(in[1], F_SETFD, FD_CLOEXEC);
	fcntl(out[0], F_SETFD, FD_CLOEXEC);
	posix_spawn_file_actions_t fa;
	posix_spawn_file_actions_init(&fa);
	posix_spawn_file_actions_adddup2(&fa, in[0], 0);
	posix_spawn_file_actions_adddup2(&fa, out[1], 1);
	posix_spawn_file_actions_addclose(&fa, in[0]);
	posix_spawn_file_actions_addclose(&fa, out[1]);
	/* not the viewer's blocked signals (sigwait) nor its ignored SIGPIPE */
	posix_spawnattr_t at;
	posix_spawnattr_init(&at);
	sigset_t none, def;
	sigemptyset(&none);
	sigemptyset(&def);
	sigaddset(&def, SIGPIPE);
	posix_spawnattr_setsigmask(&at, &none);
	posix_spawnattr_setsigdefault(&at, &def);
	posix_spawnattr_setflags(&at, POSIX_SPAWN_SETSIGMASK | POSIX_SPAWN_SETSIGDEF);
	int r = posix_spawn(&clip_pid, clip_argv[0], &fa, &at, (char *const *)clip_argv, environ);
	posix_spawn_file_actions_destroy(&fa);
	posix_spawnattr_destroy(&at);
	close(in[0]);
	close(out[1]);
	if (r) {
		fprintf(stderr, "warning: clipboard: %s: %s\n", clip_argv[0], strerror(r));
		close(in[1]);
		close(out[0]);
		return;
	}
	clip_in = in[1];
	clip_out = out[0];
	clip_wlock = SDL_CreateMutex();
	SDL_Thread *t = SDL_CreateThread(clip_reader, "clip", NULL);
	if (!clip_wlock || !t) {
		fprintf(stderr, "warning: clipboard: %s\n", SDL_GetError());
		return;
	}
	SDL_DetachThread(t);
	clip_on = true;
}

static void paste_flush(void);

/* The guest answered paste gen (err: why it is not in its clipboard). */
static void clip_ack(unsigned gen, char *err)
{
	if (err)
		fprintf(stderr, "warning: paste: the guest's clipboard was not set: %s\n", err);
	else if (gen == clip_gen && clip_text) {
		SDL_free(paste_last);
		paste_last = clip_text;
		clip_text = NULL;
	}
	if (gen == paste_gen)
		paste_flush();
	SDL_free(err);
}

/* The channel ended: nothing goes in or out any more. */
static void clip_end(void)
{
	if (!clip_on)
		return;
	clip_on = false;
	fprintf(stderr, "warning: clipboard: the channel to the machine ended, no paste and copy any more\n");
	close(clip_in);
	close(clip_out);
	clip_in = clip_out = -1;
	kill(clip_pid, SIGTERM);
	waitpid(clip_pid, NULL, 0);
	if (paste_gen)
		paste_flush();
}

static void paste_flush(void)
{
	paste_gen = 0;
	timer_off(T_PASTE);
	for (int i = 0; i < paste_n; i++)
		key(paste_q[i].evdev, paste_q[i].keysym, paste_q[i].down);
	paste_n = 0;
}

static void paste_queue(unsigned evdev, uint32_t keysym, bool down)
{
	if (paste_n == (int)SDL_arraysize(paste_q))
		paste_flush();
	paste_q[paste_n].evdev = evdev;
	paste_q[paste_n].keysym = keysym;
	paste_q[paste_n].down = down;
	paste_n++;
}

static bool is_paste_key(const SDL_KeyboardEvent *k)
{
	SDL_Keymod m = k->mod & (SDL_KMOD_CTRL | SDL_KMOD_SHIFT | SDL_KMOD_ALT | SDL_KMOD_GUI);
	bool ctrl = ck_only(m & ~SDL_KMOD_SHIFT, SDL_KMOD_CTRL);
	if (k->key == SDLK_V && ctrl)
		return true;
#ifdef __APPLE__
	if (k->key == SDLK_V && ck_only(m, SDL_KMOD_GUI)) /* Cmd+V */
		return true;
#endif
	bool shift = ck_only(m, SDL_KMOD_SHIFT);
	return (k->key == SDLK_INSERT || (k->key == SDLK_KP_0 && !(k->mod & SDL_KMOD_NUM))) && shift;
}

/* On a thread: the command with the text on stdin. */
static int paste_run(void *data)
{
	PasteJob *j = data;
	SDL_PropertiesID p = SDL_CreateProperties();
	SDL_SetPointerProperty(p, SDL_PROP_PROCESS_CREATE_ARGS_POINTER, (void *)paste_argv);
	SDL_SetNumberProperty(p, SDL_PROP_PROCESS_CREATE_STDIN_NUMBER, SDL_PROCESS_STDIO_APP);
	SDL_SetNumberProperty(p, SDL_PROP_PROCESS_CREATE_STDOUT_NUMBER, SDL_PROCESS_STDIO_APP);
	SDL_SetBooleanProperty(p, SDL_PROP_PROCESS_CREATE_STDERR_TO_STDOUT_BOOLEAN, true);
	SDL_Process *pr = SDL_CreateProcessWithProperties(p);
	SDL_DestroyProperties(p);
	if (!pr) {
		j->err = SDL_strdup(SDL_GetError());
	} else {
		SDL_IOStream *in = SDL_GetProcessInput(pr);
		size_t n = strlen(j->text);
		if (in)
			SDL_WriteIO(in, j->text, n);
		if (in)
			SDL_CloseIO(in);
		size_t olen = 0;
		int code = -1;
		char *out = SDL_ReadProcess(pr, &olen, &code);
		j->ok = code == 0;
		if (!j->ok)
			j->err = out ? out : SDL_strdup("");
		else
			SDL_free(out);
		SDL_DestroyProcess(pr);
	}
	SDL_Event e = { .type = ev_paste_done };
	e.user.data1 = j;
	SDL_PushEvent(&e);
	return 0;
}

static void paste_done(PasteJob *j)
{
	if (j->err) {
		char *s = j->err;
		size_t n = strlen(s);
		while (n && (s[n - 1] == '\n' || s[n - 1] == ' '))
			s[--n] = 0;
		fprintf(stderr, "warning: paste: the guest's clipboard was not set: %s\n", s);
	} else {
		SDL_free(paste_last);
		paste_last = j->text;
		j->text = NULL;
	}
	if (j->gen == paste_gen)
		paste_flush();
	SDL_free(j->err);
	SDL_free(j->text);
	SDL_free(j);
}

static void paste_start(void)
{
	static unsigned gens;
	paste_gen = ++gens ? gens : ++gens;
	timer_set(T_PASTE, PASTE_WAIT);
	char *text = SDL_HasClipboardText() ? SDL_GetClipboardText() : NULL;
	/* No text (an image, nothing): the guest pastes what it has. */
	if (!text || !*text || (paste_last && !strcmp(text, paste_last))) {
		SDL_free(text);
		paste_flush();
		return;
	}
	if (strlen(text) > PASTE_MAX) {
		fprintf(stderr, "warning: paste: the clipboard has %zu bytes, at most %d go into the guest\n", strlen(text),
			PASTE_MAX);
		SDL_free(text);
		paste_flush();
		return;
	}
	if (clip_on) {
		ClipJob *c = SDL_calloc(1, sizeof(ClipJob));
		char *copy = SDL_strdup(text);
		SDL_Thread *t = NULL;
		if (c && copy) {
			c->gen = paste_gen;
			c->text = copy;
			t = SDL_CreateThread(clip_writer, "clip-paste", c);
		}
		if (!t) {
			fprintf(stderr, "warning: paste: %s\n", SDL_GetError());
			SDL_free(copy);
			SDL_free(c);
			SDL_free(text);
			paste_flush();
			return;
		}
		SDL_DetachThread(t);
		SDL_free(clip_text);
		clip_text = text;
		clip_gen = paste_gen;
		return;
	}
	if (src->clipboard) {
		src->clipboard(text);
		SDL_free(paste_last);
		paste_last = text;
		paste_flush();
		return;
	}
	PasteJob *j = SDL_calloc(1, sizeof(PasteJob));
	j->gen = paste_gen;
	j->text = text;
	SDL_Thread *t = SDL_CreateThread(paste_run, "paste", j);
	if (!t) {
		fprintf(stderr, "warning: paste: %s\n", SDL_GetError());
		SDL_free(text);
		SDL_free(j);
		paste_flush();
		return;
	}
	SDL_DetachThread(t);
}

/* ---- copy: the guest's copies to the host ----
 *
 * The --copy command (vmchamp's internal gpu-copy: vmchamp-plasma watch
 * over ssh) runs while the window is open and prints each copy in the
 * guest as a line with its length and the text (UTF-8, at most PASTE_MAX
 * bytes); "-" is a copy that is no text. Each goes as C_CLIPBOARD to
 * the loop, which sets the host's clipboard only while the window has
 * the focus (see the top). */

static const char **copy_argv; /* NULL: no copy command */
static pid_t copy_pid;

/* Reads exactly n bytes (blocking); false at the end or on an error. */
static bool read_full(int fd, void *buf, size_t n)
{
	char *p = buf;
	while (n) {
		ssize_t r = read(fd, p, n);
		if (r < 0 && errno == EINTR)
			continue;
		if (r <= 0)
			return false;
		p += r;
		n -= (size_t)r;
	}
	return true;
}

/* On a thread: the command's frames to the loop, until it ends. */
static int copy_thread(void *data)
{
	int fd = (int)(intptr_t)data;
	for (;;) {
		char line[16];
		size_t n = 0;
		for (;;) {
			if (n == sizeof(line) - 1 || !read_full(fd, line + n, 1))
				goto end;
			if (line[n] == '\n')
				break;
			n++;
		}
		line[n] = 0;
		if (!strcmp(line, "-"))
			continue;
		char *e;
		long len = strtol(line, &e, 10);
		if (!n || *e || len < 0 || len > PASTE_MAX)
			goto end;
		Cmd *c = view_cmd(C_CLIPBOARD, (size_t)len);
		if (!read_full(fd, c->data, (size_t)len)) {
			SDL_free(c);
			goto end;
		}
		if (len)
			view_post(c);
		else
			SDL_free(c);
	}
end:
	close(fd);
	if (S.debug)
		fprintf(stderr, "copy: the guest's copies ended\n");
	return 0;
}

/* Starts the copy command, its stdout to copy_thread; fd (the source's
 * socket) is not handed on. */
static void copy_start(int fd)
{
	int p[2];
	if (pipe(p) < 0 || fcntl(p[0], F_SETFD, FD_CLOEXEC) < 0 || fcntl(p[1], F_SETFD, FD_CLOEXEC) < 0) {
		fprintf(stderr, "warning: copy: pipe · %s\n", strerror(errno));
		return;
	}
	posix_spawn_file_actions_t fa;
	posix_spawn_file_actions_init(&fa);
	posix_spawn_file_actions_addopen(&fa, 0, "/dev/null", O_RDONLY, 0);
	posix_spawn_file_actions_adddup2(&fa, p[1], 1);
	if (fd > 2)
		posix_spawn_file_actions_addclose(&fa, fd);
	extern char **environ;
	int err = posix_spawn(&copy_pid, copy_argv[0], &fa, NULL, (char *const *)copy_argv, environ);
	posix_spawn_file_actions_destroy(&fa);
	close(p[1]);
	if (err) {
		copy_pid = 0;
		close(p[0]);
		fprintf(stderr, "warning: copy: %s · %s\n", copy_argv[0], strerror(err));
		return;
	}
	SDL_Thread *t = SDL_CreateThread(copy_thread, "copy", (void *)(intptr_t)p[0]);
	if (!t) {
		close(p[0]);
		return;
	}
	SDL_DetachThread(t);
}

static void copy_stop(void)
{
	if (!copy_pid)
		return;
	kill(copy_pid, SIGTERM);
	waitpid(copy_pid, NULL, 0);
	copy_pid = 0;
}

/* In fullscreen with the focus the keyboard is the guest's: the host's
 * shortcuts (Super, Alt+Tab, Alt+F4, Print, ...) go to the guest
 * (X11: a keyboard grab; Wayland: keyboard-shortcuts-inhibit, which the
 * compositor may ask about once). Ctrl+Alt+F is ours before that. A
 * window keeps the host's shortcuts. What the host never gives up stays
 * its own: the VT switch (Ctrl+Alt+F1..), Ctrl+Alt+Del where the system
 * takes it, and on Wayland whatever the compositor keeps (its own way
 * out of the inhibit). */
static void keyboard_grab(void)
{
	bool want = V.focused && (SDL_GetWindowFlags(V.win) & SDL_WINDOW_FULLSCREEN);
	if (SDL_GetWindowKeyboardGrab(V.win) == want)
		return;
	SDL_SetWindowKeyboardGrab(V.win, want);
	if (S.debug)
		fprintf(stderr, "keyboard: %s\n", SDL_GetWindowKeyboardGrab(V.win) ? "the guest's (fullscreen)" : "the host's shortcuts");
}

/* Ctrl+Alt+F: fullscreen on and off (as QEMU's GTK UI); the F does not
 * reach the guest, Ctrl and Alt do (pressed and released, no harm). */
static bool fullscreen_key(const SDL_KeyboardEvent *k)
{
	static bool held;
	if (k->scancode != SDL_SCANCODE_F)
		return false;
	if (!k->down) {
		bool was = held;
		held = false;
		return was;
	}
	if (!(k->mod & SDL_KMOD_CTRL) || !(k->mod & SDL_KMOD_ALT))
		return false;
	if (!k->repeat)
		SDL_SetWindowFullscreen(V.win, !(SDL_GetWindowFlags(V.win) & SDL_WINDOW_FULLSCREEN));
	held = true;
	return true;
}

#ifdef __APPLE__
static CmdKeys CK;
#endif

static void on_key(const SDL_KeyboardEvent *k)
{
	if (fullscreen_key(k))
		return;
	unsigned ev = evdev_of(k);
	if (k->repeat) {
		/* as it was pressed; none while a paste waits */
		if (src->repeat && !paste_gen && rp_repeats(&RP, ev))
			src->repeat(ev, V.syms[ev]);
		return;
	}
	uint32_t sym = keysym_event(k);
	if (!k->down)
		rp_up(&RP, ev);
#ifdef __APPLE__
	else /* with Cmd: another key goes to the guest (cmdkeys.h) */
		rp_down(&RP, ev, sym, is_paste_key(k) || (k->mod & SDL_KMOD_GUI));
#else
	else
		rp_down(&RP, ev, sym, is_paste_key(k));
#endif
	/* A paste key: the host's text first, the keys wait for it. */
	bool start = k->down && !paste_gen && !V.no_clip && (paste_argv || clip_on || src->clipboard) &&
		is_paste_key(k);
#ifdef __APPLE__
	CkOut o[CK_OUT_MAX];
	char letter = k->key >= 'a' && k->key <= 'z' ? (char)k->key : 0;
	int n = cmdkeys_map(&CK, ev, sym, letter, k->down, o);
#else
	CkOut o[1] = { { ev, sym, k->down } };
	int n = 1;
#endif
	for (int i = 0; i < n; i++) {
		if (paste_gen || start)
			paste_queue(o[i].evdev, o[i].keysym, o[i].down);
		else
			key(o[i].evdev, o[i].keysym, o[i].down);
	}
	if (start)
		paste_start();
}

/* ---- the loop ---- */

static void handle_cmd(Cmd *c)
{
	switch (c->kind) {
	case C_SCANOUT_MEM: scanout_mem(c); break;
	case C_UPDATE_MEM: update_mem(c); break;
	case C_SCANOUT_MAP: scanout_map(c); break;
	case C_UPDATE_MAP: update_map(c); break;
	case C_SCANOUT_DMABUF: scanout_dmabuf(c); break;
	case C_UPDATE_DMABUF: update_dmabuf(c); break;
	case C_DISABLE:
		/* Black after 100 ms, the frame is kept: QEMU also says Disable
		 * when it releases the previous buffer of a page flip, after the
		 * new scanout (user report 2026-12-17). */
		S.disables++;
		if (!V.disabled)
			timer_once(T_BLACK, 100);
		/* A Disable that lasts: the cached buffers are not needed. */
		timer_once(T_DROP, 1000);
		break;
	case C_MOUSE_SET:
		V.mouse_x = c->x;
		V.mouse_y = c->y;
		if (V.mouse_on != c->flag) {
			V.mouse_on = c->flag;
			apply_cursor();
		}
		if (!V.abs)
			V.redraw = true;
		break;
	case C_CURSOR: cursor_define(c); break;
	case C_ABS: set_abs(c->flag); break;
	case C_CLIPBOARD: {
		if (V.no_clip)
			break;
		if (!V.focused) { /* dropped, not queued: see the top */
			if (S.debug)
				fprintf(stderr, "clipboard: %zu bytes from the guest dropped (no focus)\n", c->len);
			break;
		}
		/* vmchamp-copy's rules, whatever the source (cliptext.h) */
		size_t keep;
		char why[96];
		if (!cliptext_check((const char *)c->data, c->len, &keep, why, sizeof(why))) {
			fprintf(stderr, "warning: clipboard: a copy in the machine not taken · %s\n", why);
			break;
		}
		if (!keep)
			break;
		char *t = SDL_strndup((const char *)c->data, keep);
		/* What the host has already (the guest's echo of a paste):
		 * left as it is. */
		char *have = t && SDL_HasClipboardText() ? SDL_GetClipboardText() : NULL;
		bool same = have && !strcmp(have, t);
		SDL_free(have);
		if (t && !same) {
			SDL_free(paste_last); /* the guest's own copy: pasted there as is */
			paste_last = SDL_strdup(t);
			SDL_SetClipboardText(t);
			SDL_free(t);
		}
		break;
	}
	case C_CLOSED:
		fprintf(stderr, "%s\n", (const char *)c->data);
		V.status = c->x;
		V.quit = true;
		break;
	}
	cmd_free(c);
}

static void timers(void)
{
	Uint64 now = now_ns();
	for (int t = 0; t < T_N; t++) {
		if (!timer_at[t] || timer_at[t] > now)
			continue;
		timer_at[t] = 0;
		switch (t) {
		case T_BLACK:
			V.disabled = true;
			frame_changed();
			break;
		case T_DROP:
			cache_flush();
			maps_flush();
			break;
		case T_SHOW: show_window(); break;
		case T_UI: send_ui_info(); break;
		case T_PASTE:
			fprintf(stderr, "warning: paste: the guest's clipboard took longer than %d ms, the key goes on\n",
				PASTE_WAIT);
			paste_flush();
			break;
		case T_STATS:
			stats_tick();
			timer_set(T_STATS, 1000);
			break;
		case T_DUMP: dump_now(); break;
		case T_PENDING:
			if (V.npending)
				S.timeouts++;
			answer_pending();
			break;
		}
	}
}

/* Wayland without GL: one frame per frame callback of the compositor. */
static bool can_draw(void)
{
	return !V.wls || wls_ready();
}

static Sint32 wait_ms(void)
{
	if (V.redraw && V.shown && can_draw())
		return 0;
	Uint64 now = now_ns(), next = 0;
	for (int t = 0; t < T_N; t++)
		if (timer_at[t] && (!next || timer_at[t] < next))
			next = timer_at[t];
	if (!next)
		return -1;
	return next <= now ? 0 : (Sint32)MIN_((next - now + 999999) / 1000000, 60000);
}

static void handle_event(const SDL_Event *e)
{
	switch (e->type) {
	case SDL_EVENT_QUIT:
	case SDL_EVENT_WINDOW_CLOSE_REQUESTED: V.quit = true; break;
	case SDL_EVENT_KEY_DOWN:
	case SDL_EVENT_KEY_UP: on_key(&e->key); break;
	case SDL_EVENT_MOUSE_MOTION: on_motion(&e->motion); break;
	case SDL_EVENT_MOUSE_BUTTON_DOWN:
	case SDL_EVENT_MOUSE_BUTTON_UP: {
		static const int map[] = { [SDL_BUTTON_LEFT] = BTN_LEFT + 1, [SDL_BUTTON_MIDDLE] = BTN_MIDDLE + 1,
			[SDL_BUTTON_RIGHT] = BTN_RIGHT + 1, [SDL_BUTTON_X1] = BTN_SIDE + 1, [SDL_BUTTON_X2] = BTN_EXTRA + 1 };
		if (e->button.button < SDL_arraysize(map) && map[e->button.button])
			button(map[e->button.button] - 1, e->button.down);
		break;
	}
	case SDL_EVENT_MOUSE_WHEEL: {
		float dy = e->wheel.y;
		if (e->wheel.direction == SDL_MOUSEWHEEL_FLIPPED)
			dy = -dy;
		V.acc_scroll += dy;
		for (; V.acc_scroll >= 1; V.acc_scroll -= 1)
			wheel(BTN_WHEEL_UP);
		for (; V.acc_scroll <= -1; V.acc_scroll += 1)
			wheel(BTN_WHEEL_DOWN);
		break;
	}
	case SDL_EVENT_WINDOW_FOCUS_GAINED:
		V.focused = true;
		keyboard_grab();
		break;
	case SDL_EVENT_WINDOW_FOCUS_LOST:
		V.focused = false;
		keyboard_grab();
		paste_flush();
		release_all();
#ifdef __APPLE__
		cmdkeys_reset(&CK);
#endif
		break;
	case SDL_EVENT_WINDOW_ENTER_FULLSCREEN:
	case SDL_EVENT_WINDOW_LEAVE_FULLSCREEN: keyboard_grab(); break;
	case SDL_EVENT_WINDOW_MOUSE_LEAVE: V.have_last = false; break;
	case SDL_EVENT_WINDOW_PIXEL_SIZE_CHANGED:
	case SDL_EVENT_WINDOW_RESIZED:
		V.redraw = true;
		V.soft_full = true;
		timer_set(T_UI, 300);
		break;
	case SDL_EVENT_WINDOW_EXPOSED:
		V.redraw = true;
		V.soft_full = true;
		break;
	case SDL_EVENT_WINDOW_DISPLAY_CHANGED:
	case SDL_EVENT_DISPLAY_CURRENT_MODE_CHANGED:
	case SDL_EVENT_WINDOW_DISPLAY_SCALE_CHANGED: send_refresh(); break;
	default:
		if (e->type == ev_paste_done)
			paste_done(e->user.data1);
		else if (e->type == ev_clip_ack)
			clip_ack((unsigned)e->user.code, e->user.data1);
		else if (e->type == ev_clip_end)
			clip_end();
		else if (e->type == ev_quit)
			V.quit = true;
		break;
	}
}

/* SIGTERM, SIGINT, SIGHUP: a clean end (keys released in the guest). */
static int signal_thread(void *d)
{
	sigset_t *set = d;
	int sig;
	sigwait(set, &sig);
	SDL_Event e = { .type = ev_quit };
	SDL_PushEvent(&e);
	return 0;
}

/* ---- the window: GL or the window surface ---- */

static bool window_gl(void)
{
#ifdef __APPLE__
	/* the legacy context: GLSL 1.10 takes the GLES 2 shaders */
	SDL_GL_SetAttribute(SDL_GL_CONTEXT_PROFILE_MASK, SDL_GL_CONTEXT_PROFILE_COMPATIBILITY);
	SDL_GL_SetAttribute(SDL_GL_CONTEXT_MAJOR_VERSION, 2);
	SDL_GL_SetAttribute(SDL_GL_CONTEXT_MINOR_VERSION, 1);
#else
	SDL_GL_SetAttribute(SDL_GL_CONTEXT_PROFILE_MASK, SDL_GL_CONTEXT_PROFILE_ES);
	SDL_GL_SetAttribute(SDL_GL_CONTEXT_MAJOR_VERSION, 2);
	SDL_GL_SetAttribute(SDL_GL_CONTEXT_MINOR_VERSION, 0);
#endif
	SDL_GL_SetAttribute(SDL_GL_DOUBLEBUFFER, 1);
	SDL_GL_SetAttribute(SDL_GL_DEPTH_SIZE, 0);
	SDL_GL_SetAttribute(SDL_GL_ALPHA_SIZE, 0);
	V.win = SDL_CreateWindow(V.title, 1024, 768,
		SDL_WINDOW_OPENGL | SDL_WINDOW_RESIZABLE | SDL_WINDOW_HIDDEN | SDL_WINDOW_HIGH_PIXEL_DENSITY);
	if (!V.win) {
		fprintf(stderr, "error: cannot open a window · %s\n", SDL_GetError());
		return false;
	}
	V.gl = SDL_GL_CreateContext(V.win);
	if (!V.gl)
		fprintf(stderr, "error: no " GL_NAME " · %s\n", SDL_GetError());
	if (V.gl && gl_init())
		return true;
	if (V.gl)
		SDL_GL_DestroyContext(V.gl);
	V.gl = NULL;
	SDL_DestroyWindow(V.win);
	V.win = NULL;
	return false;
}

static bool window_soft(void)
{
	SDL_SetHint(SDL_HINT_FRAMEBUFFER_ACCELERATION, "0");
	V.win = SDL_CreateWindow(V.title, 1024, 768,
		SDL_WINDOW_RESIZABLE | SDL_WINDOW_HIDDEN | SDL_WINDOW_HIGH_PIXEL_DENSITY);
	if (!V.win) {
		fprintf(stderr, "error: cannot open a window · %s\n", SDL_GetError());
		return false;
	}
	if (V.wayland) {
		const char *why = NULL;
		if (wls_init(V.win, ev_wake, S.debug, &why)) {
			V.soft = V.wls = true;
			return true;
		}
		fprintf(stderr, "warning: cannot draw without OpenGL here · %s\n", why);
		SDL_DestroyWindow(V.win);
		V.win = NULL;
		return false;
	}
	if (SDL_GetWindowSurface(V.win)) {
		V.soft = true;
		return true;
	}
	fprintf(stderr, "warning: cannot draw without OpenGL here · %s\n", SDL_GetError());
	SDL_DestroyWindow(V.win);
	V.win = NULL;
	return false;
}

/* GL's renderer draws on the CPU: Mesa's llvmpipe and softpipe. */
static bool cpu_gl(const char *r)
{
	return r && (strstr(r, "llvmpipe") || strstr(r, "softpipe") || strstr(r, "SwiftShader") ||
			    strstr(r, "Software Rasterizer"));
}

/* VMCHAMP_GPUVIEW_RENDER: gl, soft or unset (soft when GL draws on the
 * CPU or there is none; GL again when soft cannot here). */
static bool open_window(void)
{
	const char *m = getenv("VMCHAMP_GPUVIEW_RENDER");
	bool gl = m && !strcmp(m, "gl"), soft = m && !strcmp(m, "soft");
	if (m && *m && !gl && !soft)
		fprintf(stderr, "warning: VMCHAMP_GPUVIEW_RENDER=%s is not gl or soft: chosen by the GPU\n", m);
	const char *why = "VMCHAMP_GPUVIEW_RENDER=soft";
	if (soft) {
		if (!window_soft() && !window_gl())
			return false;
		goto done;
	}
	if (!window_gl()) {
		why = "no " GL_NAME;
		if (gl || !window_soft())
			return false;
		goto done;
	}
	const char *r = GL.GetString ? (const char *)GL.GetString(GL_RENDERER) : NULL;
	if (gl || !cpu_gl(r))
		goto done;
	/* A copy: the string is the GL library's, and SDL unloads that
	 * with the last GL window (the "drawing:" line below read freed
	 * memory: segfault with VMCHAMP_GPUVIEW_STATS=1, 2026-12-18). */
	static char rbuf[128];
	SDL_strlcpy(rbuf, r, sizeof(rbuf));
	why = rbuf;
	SDL_GL_DestroyContext(V.gl);
	V.gl = NULL;
	SDL_DestroyWindow(V.win);
	V.win = NULL;
	if (!window_soft() && !window_gl())
		return false;
done:
#ifdef __APPLE__
	mac_menu_keys();
#endif
	/* "drawing: GL (AMD Radeon ...)", "drawing: GL (llvmpipe ...)" or
	 * "drawing: soft (why)": whether the host draws on a GPU; always,
	 * one line in the viewer's log. */
	{
		const char *how = why;
		if (!V.soft) {
			how = GL.GetString ? (const char *)GL.GetString(GL_RENDERER) : NULL;
			if (!how)
				how = "?";
		}
		fprintf(stderr, "drawing: %s (%s)\n", V.wls ? "soft, wl_shm" : V.soft ? "soft" : "GL", how);
	}
	return true;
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
	const char *fdarg = NULL, *vnc = NULL, *krun = NULL;
	V.title = "vmchamp";
	static const char *paste[64], *copy[64], *clip[64];
	int npaste = 0, ncopy = 0, nclip = 0;
	for (int i = 1; i < argc; i++) {
		const char *a = argv[i], *v = NULL;
		if (!strcmp(a, "--no-clipboard")) {
			V.no_clip = true;
			continue;
		}
		const char *opts[] = { "--fd", "--title", "--dump-frame", "--paste", "--vnc", "--copy", "--krun", "--clip" };
		int which = -1;
		for (int o = 0; o < (int)SDL_arraysize(opts); o++) {
			size_t l = strlen(opts[o]);
			if (!strncmp(a, opts[o], l) && (a[l] == 0 || a[l] == '=')) {
				which = o;
				v = a[l] == '=' ? a + l + 1 : NULL;
			}
		}
		if (!strcmp(a, "--help") || !strcmp(a, "-h")) {
			printf("Shows the screen of a vmchamp machine: QEMU's D-Bus display, vmchamp-krun's\n"
			       "display (macOS) or a VNC desktop. vmchamp starts it (start --desktop); fd N is\n"
			       "a socket QEMU took with add_client, --krun SOCKET vmchamp-krun's display socket,\n"
			       "--vnc SOCKET a VNC server's Unix socket (security type None).\n\n"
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
			V.title = v;
		else if (which == 2)
			V.dump = v;
		else if (which == 4)
			vnc = v;
		else if (which == 5) {
			if (ncopy == (int)SDL_arraysize(copy) - 1)
				return usage_error("too many %s", "--copy");
			copy[ncopy++] = v;
		} else if (which == 6)
			krun = v;
		else if (which == 7) {
			if (nclip >= (int)SDL_arraysize(clip) - 1)
				return usage_error("too many %s", "--clip");
			clip[nclip++] = v;
		} else if (npaste < (int)SDL_arraysize(paste) - 1)
			paste[npaste++] = v;
		else
			return usage_error("too many %s", "--paste");
	}
	if (npaste)
		paste_argv = paste;
	if (ncopy && !V.no_clip)
		copy_argv = copy;
	if (nclip && !V.no_clip)
		clip_argv = clip;
	/* "p · vmchamp · Ctrl+Alt+F: fullscreen": the machine, whose window
	 * it is, and the one key the viewer has. */
	static char title[256];
	if (!strcmp(V.title, "vmchamp"))
		snprintf(title, sizeof(title), "vmchamp · Ctrl+Alt+F: fullscreen");
	else
		snprintf(title, sizeof(title), "%s · vmchamp · Ctrl+Alt+F: fullscreen", V.title);
	V.title = title;
	if (vnc && (fdarg || npaste || ncopy || krun || nclip))
		return usage_error("%s goes without --fd, --krun, --paste, --copy and --clip", "--vnc");
	if (nclip && (npaste || ncopy))
		return usage_error("%s goes without --paste and --copy", "--clip");
	if (krun && fdarg)
		return usage_error("%s goes without --fd", "--krun");
	if (krun) {
		if (!&src_krun)
			return usage_error("%s: this viewer is built without it", "--krun");
		src = &src_krun;
		source_args.host = krun;
		struct stat st;
		if (stat(krun, &st) < 0 || !S_ISSOCK(st.st_mode))
			return usage_error("--krun %s is not a socket", krun);
	} else if (vnc) {
		src = &src_vnc;
		source_args.host = vnc;
		struct stat st;
		if (stat(vnc, &st) < 0 || !S_ISSOCK(st.st_mode))
			return usage_error("--vnc %s is not a socket", vnc);
	} else {
#ifndef __linux__
		return usage_error("%s is missing (QEMU's display is Linux only)", "--krun");
#endif
		if (!fdarg)
			return usage_error("%s is missing", "--fd");
		char *end;
		errno = 0;
		long fd = strtol(fdarg, &end, 10);
		if (errno || *end || end == fdarg || fd < 0 || fd > INT_MAX)
			return usage_error("--fd %s is not a number", fdarg);
		source_args.fd = (int)fd;
	}

	/* Before any thread: GLib (in the D-Bus source) must not load the
	 * host's GIO modules (another GLib); SDL: no signal handlers of its
	 * own, the screensaver as usual. */
	setenv("GIO_MODULE_DIR", "/nonexistent", 1);
	unsetenv("GIO_EXTRA_MODULES");
	setenv("GIO_USE_VFS", "local", 1);
	sigset_t sigs;
	sigemptyset(&sigs);
	sigaddset(&sigs, SIGTERM);
	sigaddset(&sigs, SIGINT);
	sigaddset(&sigs, SIGHUP);
	pthread_sigmask(SIG_BLOCK, &sigs, NULL);
	signal(SIGPIPE, SIG_IGN);
	SDL_SetHint(SDL_HINT_NO_SIGNAL_HANDLERS, "1");
	SDL_SetHint(SDL_HINT_VIDEO_ALLOW_SCREENSAVER, "1");
	SDL_SetHint(SDL_HINT_MOUSE_FOCUS_CLICKTHROUGH, "1");
#ifdef __linux__
	SDL_SetHint(SDL_HINT_VIDEO_FORCE_EGL, "1");
#endif
	SDL_SetHint(SDL_HINT_APP_ID, "vmchamp");
	/* Alt+Tab goes to the guest while the keyboard is grabbed (X11). */
	SDL_SetHint(SDL_HINT_ALLOW_ALT_TAB_WHILE_GRABBED, "0");
	SDL_SetAppMetadata("vmchamp", NULL, "vmchamp");
	if (!SDL_Init(SDL_INIT_VIDEO | SDL_INIT_EVENTS)) {
		fprintf(stderr, "error: cannot open a display · %s\n", SDL_GetError());
		return 1;
	}
	const char *drv = SDL_GetCurrentVideoDriver();
	V.wayland = drv && !strcmp(drv, "wayland");
	ev_wake = SDL_RegisterEvents(5);
	ev_paste_done = ev_wake + 1;
	ev_quit = ev_wake + 2;
	ev_clip_ack = ev_wake + 3;
	ev_clip_end = ev_wake + 4;
	q_lock = SDL_CreateMutex();

	const char *stats = getenv("VMCHAMP_GPUVIEW_STATS");
	if (stats && !strcmp(stats, "1")) {
		S.on = true;
		timer_set(T_STATS, 1000);
	}
	const char *dbg = getenv("VMCHAMP_GPUVIEW_DEBUG");
	S.debug = dbg && !strcmp(dbg, "1");
	if (!open_window())
		return 1;
#ifndef __APPLE__
	/* The keymap, for the dead keys: only a VNC server goes by keysyms. */
	if (V.wayland && src == &src_vnc && !hk_wayland_init(SDL_GetPointerProperty(SDL_GetWindowProperties(V.win),
						     SDL_PROP_WINDOW_WAYLAND_DISPLAY_POINTER, NULL)))
		fprintf(stderr, "warning: dead keys do nothing here · libxkbcommon and libwayland 1.20 or newer needed\n");
#endif
	/* The window's icon (Wayland: xdg-toplevel-icon, X11: _NET_WM_ICON);
	 * no .desktop file is written anywhere. */
	SDL_Surface *icon = SDL_CreateSurfaceFrom(128, 128, SDL_PIXELFORMAT_ABGR8888, (void *)icon128_rgba, 128 * 4);
	SDL_Surface *icon64 = SDL_CreateSurfaceFrom(64, 64, SDL_PIXELFORMAT_ABGR8888, (void *)icon64_rgba, 64 * 4);
	if (icon) {
		if (icon64)
			SDL_AddSurfaceAlternateImage(icon, icon64);
		SDL_SetWindowIcon(V.win, icon);
		SDL_DestroySurface(icon);
	}
	SDL_DestroySurface(icon64);
	if (!V.soft) {
		/* Drawn when a frame comes: no wait for the vblank here (it
		 * would hold the queue); VMCHAMP_GPUVIEW_VSYNC=1 waits. */
		const char *vs = getenv("VMCHAMP_GPUVIEW_VSYNC");
		SDL_GL_SetSwapInterval(vs && !strcmp(vs, "1") ? 1 : 0);
	}
	SDL_Thread *st = SDL_CreateThread(signal_thread, "signals", &sigs);
	if (st)
		SDL_DetachThread(st);
	if (!src->start())
		return 1;
	if (copy_argv)
		copy_start(source_args.fd);
	if (clip_argv)
		clip_start();
	timer_set(T_SHOW, 1000);

	while (!V.quit) {
		SDL_Event e;
		if (SDL_WaitEventTimeout(&e, wait_ms())) {
			do
				handle_event(&e);
			while (!V.quit && SDL_PollEvent(&e));
		}
		for (Cmd *c = take_cmds(), *n; c; c = n) {
			n = c->next;
			if (V.quit) {
				if (c->kind == C_UPDATE_DMABUF && c->token)
					src->answer(c->token);
				cmd_free(c);
				continue;
			}
			handle_cmd(c);
		}
		timers();
		if (V.redraw && !V.quit && can_draw())
			render();
	}

	/* Nothing stays pressed in the guest. */
	release_all();
	/* The channel's end: the command ends with its stdin. */
	if (clip_on)
		close(clip_in);
	answer_pending();
	copy_stop();
	src->stop();
	cache_flush();
	maps_flush();
	surf_clear(&heap);
	if (V.wls)
		wls_quit();
#ifndef __APPLE__
	hk_wayland_quit();
#endif
	return V.status;
}
