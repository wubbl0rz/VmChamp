// SPDX-License-Identifier: GPL-3.0-only
/*
 * vmchamp-gpuview's source for container machines (and vm machines
 * without a GPU desktop): a VNC server, the machine's Xvnc :20 through
 * vmchamp's forward, a Unix socket (--vnc PATH). libvncclient, linked
 * statically, no TLS or JPEG: security type None only, so a machine
 * cannot make the viewer ask for a password.
 *
 * Its thread owns the connection: it reads the server's messages and
 * writes everything, the core's input too (queued by the ops, a pipe
 * wakes the thread), so there is one writer. Keys go as QEMU extended key
 * events: Xvnc goes by the keysym, the character the host's layout gives
 * with the modifiers that are down (keysym_event); the key's position only
 * tells it which key it is. The window size goes as
 * SetDesktopSize: Xvnc follows the window. The clipboard: the core's
 * paste sends the host's text (ClientCutText) right before the paste key;
 * the server's cut text sets the host's clipboard (not PRIMARY).
 */
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <arpa/inet.h>
#include <sys/socket.h>
#include <sys/un.h>

#include <SDL3/SDL.h>
#include <rfb/rfbclient.h>

#include "view.h"
#include "bounds.h"

enum { I_KEY, I_REPEAT, I_BUTTON, I_ABS, I_SIZE, I_CUT };

typedef struct In {
	struct In *next;
	int kind;
	int a, b;
	uint32_t c;
	char *text;
} In;

static struct {
	rfbClient *cl;
	SDL_Thread *thread;
	SDL_Mutex *lock;
	In *head, **tail;
	int wake[2];
	bool stop;
	int x, y, mask;
	bool ext_ok;
	int repeats; /* sent, and no answer of the server since (send_repeat) */
	/* Held back while the core is behind (queue_room): the whole frame
	 * (scanout) or the rect of what changed (dirty), sent from the frame
	 * buffer when there is room (flush). */
	bool scanout, dirty;
	int dx0, dy0, dx1, dy1;
	char why[160]; /* why on_resize refused the server's size */
} N = { .wake = { -1, -1 } };

static void closed(int status, const char *line)
{
	Cmd *c = view_cmd(C_CLOSED, strlen(line) + 1);
	c->x = status;
	memcpy(c->data, line, strlen(line) + 1);
	view_post(c);
}

/* ---- the core's input (core's thread) -> our queue ---- */

static void push(In *e)
{
	SDL_LockMutex(N.lock);
	e->next = NULL;
	*N.tail = e;
	N.tail = &e->next;
	SDL_UnlockMutex(N.lock);
	char b = 0;
	while (write(N.wake[1], &b, 1) < 0 && errno == EINTR)
		;
}

static void push3(int kind, int a, int b, uint32_t c)
{
	In *e = SDL_calloc(1, sizeof(In));
	if (!e)
		return;
	e->kind = kind;
	e->a = a;
	e->b = b;
	e->c = c;
	push(e);
}

static void op_key(unsigned evdev, uint32_t keysym, bool down)
{
	push3(I_KEY, (int)evdev, down, keysym);
}

static void op_repeat(unsigned evdev, uint32_t keysym)
{
	push3(I_REPEAT, (int)evdev, 0, keysym);
}

static void op_button(int b, bool down)
{
	push3(I_BUTTON, b, down, 0);
}

static void op_abs(int x, int y)
{
	push3(I_ABS, x, y, 0);
}

static void op_rel(int dx, int dy)
{
}

static void op_ui_info(int w, int h, int mmw, int mmh)
{
	push3(I_SIZE, w, h, 0);
}

static void op_refresh(int mhz)
{
}

static void op_answer(void *token)
{
}

static void op_clipboard(const char *text)
{
	In *e = SDL_calloc(1, sizeof(In));
	if (!e)
		return;
	e->kind = I_CUT;
	e->text = SDL_strdup(text);
	push(e);
}

/* ---- on our thread ---- */

/* VNC buttons: bits of the mask; 8 (back) is bit 7, 9 has none. */
static int button_bit(int b)
{
	switch (b) {
	case BTN_LEFT: return 1;
	case BTN_MIDDLE: return 2;
	case BTN_RIGHT: return 4;
	case BTN_WHEEL_UP: return 8;
	case BTN_WHEEL_DOWN: return 16;
	case BTN_SIDE: return 128;
	}
	return 0;
}

static void send_cut(const char *t)
{
	size_t n = strlen(t);
	if (SendClientCutTextUTF8(N.cl, (char *)t, (int)n))
		return;
	/* the classic message is Latin-1 */
	char *l = SDL_malloc(n + 1);
	size_t o = 0;
	if (!l)
		return;
	for (const unsigned char *p = (const unsigned char *)t; *p;) {
		uint32_t cp;
		int k;
		if (*p < 0x80) {
			cp = *p;
			k = 1;
		} else if ((*p & 0xe0) == 0xc0 && p[1]) {
			cp = ((p[0] & 0x1f) << 6) | (p[1] & 0x3f);
			k = 2;
		} else if ((*p & 0xf0) == 0xe0 && p[1] && p[2]) {
			cp = 0x10000;
			k = 3;
		} else {
			cp = 0x10000;
			k = 1;
			while (p[k] && (p[k] & 0xc0) == 0x80)
				k++;
		}
		l[o++] = cp < 0x100 ? (char)cp : '?';
		p += k;
	}
	SendClientCutText(N.cl, l, (int)o);
	SDL_free(l);
}

/* SetDesktopSize: one screen of the window's size, with the id the
 * server gave its screen (ExtendedDesktopSize). Not libvncclient's
 * SendExtDesktopSize: it sends the screen's id, position and flags
 * uninitialised; Xvnc then closes the connection ("configured a
 * different screen layout than requested") or keeps the garbage id, and
 * an id 0 libvncclient ignores (its screen stays unknown, it skipped every
 * later resize and never took the server's new size). With no screen
 * known (none yet, or id 0 from an older viewer) it goes as id 1:
 * --vnc is vmchamp's Xvnc, which knows SetDesktopSize. The server
 * answers with its new size (on_resize). */
static void send_size(int w, int h)
{
	rfbClient *cl = N.cl;
	if (w <= 0 || h <= 0 || w > 16384 || h > 16384)
		return;
	bool known = cl->screen.width && cl->screen.height;
	if (known && w == cl->width && h == cl->height)
		return;
	rfbSetDesktopSizeMsg m;
	memset(&m, 0, sizeof(m));
	m.type = rfbSetDesktopSize;
	m.width = htons((uint16_t)w);
	m.height = htons((uint16_t)h);
	m.numberOfScreens = 1;
	rfbExtDesktopScreen s = cl->screen; /* id and flags as the server sent them */
	if (!known) {
		memset(&s, 0, sizeof(s));
		s.id = htonl(1);
	}
	s.x = 0;
	s.y = 0;
	s.width = htons((uint16_t)w);
	s.height = htons((uint16_t)h);
	if (WriteToRFBServer(cl, (char *)&m, sz_rfbSetDesktopSizeMsg))
		WriteToRFBServer(cl, (char *)&s, sz_rfbExtDesktopScreen);
}

static void send_key(unsigned evdev, uint32_t keysym, bool down)
{
	unsigned q = evdev < qnum_from_linux_len ? qnum_from_linux[evdev] : 0;
	if (!(N.ext_ok && q && SendExtendedKeyEvent(N.cl, keysym, q, down)) && keysym)
		SendKeyEvent(N.cl, keysym, down);
}

/* A repeat of a held key: pressed again, as VNC clients do. After each the
 * server is asked for one pixel, which it sends once it has read the key
 * (on_update): with REPEAT_MAX unanswered the next are dropped, so a server
 * that lags does not type on after the key is released. */
#define REPEAT_MAX 4

static void send_repeat(unsigned evdev, uint32_t keysym)
{
	if (N.repeats >= REPEAT_MAX)
		return;
	N.repeats++;
	send_key(evdev, keysym, true);
	SendFramebufferUpdateRequest(N.cl, 0, 0, 1, 1, FALSE);
}

static void drain(void)
{
	char buf[64];
	while (read(N.wake[0], buf, sizeof(buf)) > 0)
		;
	SDL_LockMutex(N.lock);
	In *e = N.head;
	N.head = NULL;
	N.tail = &N.head;
	SDL_UnlockMutex(N.lock);
	for (In *n; e; e = n) {
		n = e->next;
		switch (e->kind) {
		case I_KEY: send_key((unsigned)e->a, e->c, e->b); break;
		case I_REPEAT: send_repeat((unsigned)e->a, e->c); break;
		case I_BUTTON: {
			int bit = button_bit(e->a);
			N.mask = e->b ? N.mask | bit : N.mask & ~bit;
			SendPointerEvent(N.cl, N.x, N.y, N.mask);
			break;
		}
		case I_ABS:
			N.x = e->a;
			N.y = e->b;
			SendPointerEvent(N.cl, N.x, N.y, N.mask);
			break;
		case I_SIZE: send_size(e->a, e->b); break;
		case I_CUT: send_cut(e->text); break;
		}
		SDL_free(e->text);
		SDL_free(e);
	}
}

/* The rect of the frame buffer to the core: a scanout of it all, or an
 * update. */
static void post_rect(rfbClient *cl, CmdKind kind, int x, int y, int w, int h)
{
	Cmd *c = view_cmd(kind, (size_t)w * h * 4);
	c->x = x;
	c->y = y;
	c->w = w;
	c->h = h;
	c->stride = w * 4;
	c->fmt = PIX_X8R8G8B8;
	for (int r = 0; r < h; r++)
		memcpy(c->data + (size_t)r * w * 4, cl->frameBuffer + ((size_t)(y + r) * cl->width + x) * 4, (size_t)w * 4);
	view_post(c);
}

/* What was held back goes, if the core has room for it now. */
static void flush(rfbClient *cl)
{
	if (N.scanout) {
		if (!queue_room(view_queued(), (size_t)cl->width * cl->height * 4))
			return;
		N.scanout = N.dirty = false;
		post_rect(cl, C_SCANOUT_MEM, 0, 0, cl->width, cl->height);
	} else if (N.dirty) {
		int w = N.dx1 - N.dx0, h = N.dy1 - N.dy0;
		if (!queue_room(view_queued(), (size_t)w * h * 4))
			return;
		N.dirty = false;
		post_rect(cl, C_UPDATE_MEM, N.dx0, N.dy0, w, h);
	}
}

/* A new size: a black frame of it (the updates fill it). The server's
 * size is refused before anything is allocated: up to 65535 x 65535 (16
 * GiB) otherwise; the connection ends. */
static rfbBool on_resize(rfbClient *cl)
{
	free(cl->frameBuffer);
	cl->frameBuffer = NULL;
	N.scanout = N.dirty = false;
	if (!dim_ok(cl->width, cl->height)) {
		snprintf(N.why, sizeof(N.why), "the server's desktop is %dx%d, at most %dx%d", cl->width, cl->height, MAX_DIM,
			MAX_DIM);
		return FALSE;
	}
	size_t n = (size_t)cl->width * cl->height * 4;
	cl->frameBuffer = calloc(1, n);
	if (!cl->frameBuffer) {
		snprintf(N.why, sizeof(N.why), "no memory for a desktop of %dx%d", cl->width, cl->height);
		return FALSE;
	}
	N.scanout = true;
	flush(cl);
	return TRUE;
}

/* A rect changed: a copy to the core, or, while it is behind, into the
 * rect held back. */
static void on_update(rfbClient *cl, int x, int y, int w, int h)
{
	if (!cl->frameBuffer || w <= 0 || h <= 0 || !rect_in(x, y, w, h, cl->width, cl->height))
		return;
	if (!x && !y)
		N.repeats = 0;
	flush(cl);
	if (N.scanout)
		return;
	if (!N.dirty && queue_room(view_queued(), (size_t)w * h * 4)) {
		post_rect(cl, C_UPDATE_MEM, x, y, w, h);
		return;
	}
	if (!N.dirty) {
		N.dx0 = x, N.dy0 = y, N.dx1 = x + w, N.dy1 = y + h;
		N.dirty = true;
	} else {
		N.dx0 = x < N.dx0 ? x : N.dx0;
		N.dy0 = y < N.dy0 ? y : N.dy0;
		N.dx1 = x + w > N.dx1 ? x + w : N.dx1;
		N.dy1 = y + h > N.dy1 ? y + h : N.dy1;
	}
	flush(cl);
}

/* A copy in the machine for the host's clipboard. TigerVNC's server ends
 * the text with a NUL (its extended clipboard), which the clipboard
 * filter would refuse as a control character: trailing NULs go, one
 * inside the text still counts. */
static void post_text(const char *t, int n)
{
	while (n > 0 && t[n - 1] == '\0')
		n--;
	if (n <= 0 || n > (1 << 20))
		return;
	Cmd *c = view_cmd(C_CLIPBOARD, (size_t)n);
	memcpy(c->data, t, (size_t)n);
	view_post(c);
}

static void on_cut_utf8(rfbClient *cl, const char *t, int n)
{
	post_text(t, n);
}

/* Latin-1 to UTF-8 */
static void on_cut(rfbClient *cl, const char *t, int n)
{
	if (n <= 0 || n > (1 << 19))
		return;
	char *u = SDL_malloc((size_t)n * 2);
	int o = 0;
	if (!u)
		return;
	for (int i = 0; i < n; i++) {
		unsigned char ch = (unsigned char)t[i];
		if (ch < 0x80) {
			u[o++] = (char)ch;
		} else {
			u[o++] = (char)(0xc0 | (ch >> 6));
			u[o++] = (char)(0x80 | (ch & 0x3f));
		}
	}
	post_text(u, o);
	SDL_free(u);
}

/* The server's pointer shape: pixels in our format (B G R X), a mask
 * byte per pixel. */
static void on_cursor(rfbClient *cl, int hx, int hy, int w, int h, int bpp)
{
	if (w <= 0 || h <= 0 || w > 512 || h > 512 || bpp != 4 || !cl->rcSource || !cl->rcMask)
		return;
	Cmd *c = view_cmd(C_CURSOR, (size_t)w * h * 4);
	c->w = w;
	c->h = h;
	c->x = hx < 0 ? 0 : hx >= w ? w - 1 : hx;
	c->y = hy < 0 ? 0 : hy >= h ? h - 1 : hy;
	for (int i = 0; i < w * h; i++) {
		memcpy(c->data + 4 * i, cl->rcSource + 4 * i, 3);
		c->data[4 * i + 3] = cl->rcMask[i] ? 0xff : 0;
	}
	view_post(c);
}

static void quiet(const char *fmt, ...)
{
}

static int run(void *d)
{
	rfbClient *cl = N.cl;
	char line[512];
	for (;;) {
		if (N.stop) {
			drain(); /* the last input (released keys) goes out */
			return 0;
		}
		if (!cl->buffered) {
			flush(cl);
			struct pollfd p[2] = { { cl->sock, POLLIN, 0 }, { N.wake[0], POLLIN, 0 } };
			/* held back: looks again for room soon */
			int r = poll(p, 2, N.scanout || N.dirty ? 10 : 500);
			if (r < 0 && errno != EINTR)
				break;
			if (p[1].revents)
				drain();
			if (N.stop)
				continue;
			if (!(p[0].revents & (POLLIN | POLLHUP | POLLERR)))
				continue;
		}
		if (!HandleRFBServerMessage(cl))
			break;
	}
	if (!N.stop && N.why[0]) {
		snprintf(line, sizeof(line), "error: closed the desktop · %s", N.why);
		closed(1, line);
	} else if (!N.stop) {
		snprintf(line, sizeof(line), "closed the desktop · the server ended the connection");
		closed(0, line);
	}
	return 0;
}

/* A stream socket connected to the Unix socket at path, non-blocking (as
 * libvncclient's own), or RFB_INVALID_SOCKET with the reason on stderr. */
static int connect_unix(const char *path)
{
	struct sockaddr_un a = { .sun_family = AF_UNIX };
	if (strlen(path) >= sizeof(a.sun_path)) {
		fprintf(stderr, "error: no VNC desktop on %s · the path is longer than %zu bytes\n",
			path, sizeof(a.sun_path) - 1);
		return RFB_INVALID_SOCKET;
	}
	memcpy(a.sun_path, path, strlen(path) + 1);
	int s = socket(AF_UNIX, SOCK_STREAM, 0);
	if (s < 0) {
		fprintf(stderr, "error: socket · %s\n", strerror(errno));
		return RFB_INVALID_SOCKET;
	}
	fcntl(s, F_SETFD, FD_CLOEXEC);
	int r;
	while ((r = connect(s, (struct sockaddr *)&a, sizeof(a))) < 0 && errno == EINTR)
		;
	if (r < 0) {
		fprintf(stderr, "error: no VNC desktop on %s · %s\n", path, strerror(errno));
		close(s);
		return RFB_INVALID_SOCKET;
	}
	fcntl(s, F_SETFL, fcntl(s, F_GETFL) | O_NONBLOCK);
	return s;
}

static bool op_start(void)
{
	N.lock = SDL_CreateMutex();
	N.tail = &N.head;
	if (pipe(N.wake) < 0) {
		fprintf(stderr, "error: pipe · %s\n", strerror(errno));
		return false;
	}
	for (int i = 0; i < 2; i++) {
		int fl = fcntl(N.wake[i], F_GETFL);
		fcntl(N.wake[i], F_SETFL, fl | O_NONBLOCK);
		fcntl(N.wake[i], F_SETFD, FD_CLOEXEC);
	}
	rfbClientLog = quiet;
	rfbClient *cl = rfbGetClient(8, 3, 4);
	if (!cl)
		return false;
	cl->format.redShift = 16;
	cl->format.greenShift = 8;
	cl->format.blueShift = 0;
	cl->MallocFrameBuffer = on_resize;
	cl->GotFrameBufferUpdate = on_update;
	cl->GotXCutText = on_cut;
	cl->GotXCutTextUTF8 = on_cut_utf8;
	cl->GotCursorShape = on_cursor;
	cl->canHandleNewFBSize = TRUE;
	cl->appData.useRemoteCursor = TRUE;
	cl->appData.encodingsString = "tight zrle copyrect zlib hextile raw";
	cl->appData.compressLevel = 1;
	cl->appData.enableJPEG = FALSE;
	cl->appData.shareDesktop = TRUE;
	cl->serverHost = strdup(source_args.host);
	cl->serverPort = 0;
	/* Connected here, not by libvncclient: its connect() gets the
	 * address's length as sizeof(sun_family) + the path's, which on
	 * macOS (sun_len before a one-byte sun_family) cuts the path's last
	 * character off. With a socket of its own, as after -listen, it only
	 * talks (listenSpecified skips its connect). */
	cl->sock = connect_unix(source_args.host);
	if (cl->sock == RFB_INVALID_SOCKET) {
		rfbClientCleanup(cl);
		return false;
	}
	cl->listenSpecified = TRUE;
	/* rfbInitClient frees the client (and closes the socket) when it fails */
	if (!rfbInitClient(cl, NULL, NULL)) {
		if (N.why[0])
			fprintf(stderr, "error: no VNC desktop on %s · %s\n", source_args.host, N.why);
		else
			fprintf(stderr, "error: no VNC desktop on %s\n", source_args.host);
		return false;
	}
	N.cl = cl;
	N.ext_ok = true;
	Cmd *a = view_cmd(C_ABS, 0);
	a->flag = true;
	view_post(a);
	N.thread = SDL_CreateThread(run, "vnc", NULL);
	return N.thread != NULL;
}

static void op_stop(void)
{
	if (!N.thread)
		return;
	N.stop = true;
	char b = 0;
	while (write(N.wake[1], &b, 1) < 0 && errno == EINTR)
		;
	SDL_WaitThread(N.thread, NULL);
	N.thread = NULL;
}

const SourceOps src_vnc = {
	.name = "vnc",
	.start = op_start,
	.key = op_key,
	.repeat = op_repeat,
	.button = op_button,
	.abs = op_abs,
	.rel = op_rel,
	.ui_info = op_ui_info,
	.refresh = op_refresh,
	.answer = op_answer,
	.clipboard = op_clipboard,
	.stop = op_stop,
};
