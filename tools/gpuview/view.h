// SPDX-License-Identifier: GPL-3.0-only
/*
 * vmchamp-gpuview: the interface between the viewer core (gpuview.c: the
 * window, drawing, keyboard, mouse, clipboard; SDL3 only) and a source of
 * frames (src_dbus.c: QEMU's D-Bus display; src_krun.c: vmchamp-krun's
 * display on macOS; src_vnc.c: a VNC server).
 *
 * A source runs on its own thread. It hands what it gets to the core as
 * commands (view_cmd, view_post), which the core works through on its
 * thread; the core calls the source's ops from its thread.
 */
#ifndef VIEW_H
#define VIEW_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#define MAX_PLANES 4
#define MAX_DIM 16384

/* pixman's format codes (PIXMAN_FORMAT(bpp, type, a, r, g, b)), the frame
 * formats of the commands: 32-bit words in host (little) endian. */
#define PIXFMT(bpp, type, a, r, g, b) \
	(((uint32_t)(bpp) << 24) | ((type) << 16) | ((a) << 12) | ((r) << 8) | ((g) << 4) | (b))
#define PT_ARGB 2
#define PT_ABGR 3
#define PT_BGRA 8
#define PT_RGBA 9
#define PIX_X8R8G8B8 PIXFMT(32, PT_ARGB, 0, 8, 8, 8)
#define PIX_R5G6B5 PIXFMT(16, PT_ARGB, 0, 5, 6, 5)

/* Mouse buttons, QEMU's numbers (org.qemu.Display1.Mouse). */
enum { BTN_LEFT, BTN_MIDDLE, BTN_RIGHT, BTN_WHEEL_UP, BTN_WHEEL_DOWN, BTN_SIDE, BTN_EXTRA, BTN_N };

typedef enum {
	C_SCANOUT_MEM,    /* w h stride fmt, data: the frame */
	C_UPDATE_MEM,     /* x y w h stride fmt, data: the rect's rows */
	C_SCANOUT_MAP,    /* fd[0] (ours to close) off w h stride fmt: a shared frame */
	C_UPDATE_MAP,     /* x y w h: changed in the shared frame */
	C_SCANOUT_DMABUF, /* fd[nfd] planes fourcc offs strides bw bh x y w h mod flip */
	C_UPDATE_DMABUF,  /* x y w h token: answered through ops.answer */
	C_DISABLE,        /* the display is off (maybe only between two frames) */
	C_MOUSE_SET,      /* x y flag(on): the guest pointer */
	C_CURSOR,         /* w h x y (hotspot), data: B G R A bytes */
	C_ABS,            /* flag: absolute pointer (tablet) or relative */
	C_CLIPBOARD,      /* data: UTF-8 text the guest copied */
	C_CLOSED,         /* x: exit status, data: the line for stderr */
} CmdKind;

typedef struct Cmd {
	struct Cmd *next;
	CmdKind kind;
	int x, y, w, h;
	uint32_t stride, fmt;
	size_t off;
	int nfd, fd[MAX_PLANES];
	int planes, bw, bh;
	uint32_t fourcc, offs[MAX_PLANES], strides[MAX_PLANES];
	uint64_t mod;
	bool flag;
	void *token;
	size_t len;
	uint8_t data[];
} Cmd;

/* A new command with len bytes of data (zeroed, nfd 0). */
Cmd *view_cmd(CmdKind kind, size_t len);
/* Hands it to the core (any thread). */
void view_post(Cmd *c);
/* The bytes of data of the commands posted that the core has not taken
 * yet (any thread); a source holds back frame data beyond QUEUE_MAX
 * (bounds.h). */
size_t view_queued(void);

typedef struct {
	const char *name;
	/* Starts the source's thread; false (and a line on stderr) when it
	 * cannot. */
	bool (*start)(void);
	/* A key: evdev is the Linux key code, keysym the X11 keysym of what
	 * the host's layout gives (0 unknown). */
	void (*key)(unsigned evdev, uint32_t keysym, bool down);
	/* The host repeats a held key (repeat.h), keysym as it was pressed;
	 * NULL: the guest repeats it itself. */
	void (*repeat)(unsigned evdev, uint32_t keysym);
	void (*button)(int b, bool down);
	void (*abs)(int x, int y); /* guest pixels */
	void (*rel)(int dx, int dy);
	/* The window's size in pixels and millimetres. */
	void (*ui_info)(int w, int h, int mmw, int mmh);
	void (*refresh)(int mhz); /* the monitor's refresh rate, mHz */
	void (*answer)(void *token);
	/* Sets the guest's clipboard (a copy of text); NULL: the core runs
	 * the --paste command instead. Returns at once. */
	void (*clipboard)(const char *text);
	/* Ends the thread; outstanding calls are sent first. */
	void (*stop)(void);
} SourceOps;

/* Options of the command line a source reads. */
typedef struct {
	int fd;           /* --fd */
	const char *host; /* --vnc HOST:PORT or a socket path, --krun's socket */
} SourceArgs;

extern const SourceOps src_dbus, src_krun, src_vnc;
extern SourceArgs source_args;

/* Linux evdev key code -> QEMU key number (XT scancode), keymap.h */
extern const unsigned short qnum_from_linux[];
extern const unsigned int qnum_from_linux_len;

#endif
