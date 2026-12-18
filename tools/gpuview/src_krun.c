// SPDX-License-Identifier: GPL-3.0-or-later
/*
 * vmchamp-gpuview's source for vm machines on macOS: the display socket
 * of vmchamp-krun (--krun SOCKET), protocol in krun_display.h.
 *
 * Its thread owns the connection: it reads the helper's messages and
 * writes everything, the core's input too (queued by the ops, a pipe
 * wakes the thread), so there is one writer and the core never waits on
 * the socket. A frame is a shared memory object: the core maps it
 * (C_SCANOUT_MAP) and reads the changed rows when it paints
 * (C_UPDATE_MAP). Keys go as evdev codes (the guest's layout decides),
 * the pointer as absolute positions over the scanout. The window size
 * goes as KD_SIZE when it changed; the core sends it only once the size
 * settles. No clipboard of its own: the core's --clip channel carries it
 * (vmchamp internal desktop-clip, over ssh into the machine's X screen).
 */
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <unistd.h>

#include <SDL3/SDL.h>

#include "krun_display.h"
#include "view.h"

#define MAX_FDS 16
#define OUT_MAX (64 * 1024)

static struct {
	int sock;
	SDL_Thread *thread;
	SDL_Mutex *lock;
	int wake[2];
	bool stop;
	/* the core's input, KdMsg records not yet written (under lock) */
	uint8_t *out;
	size_t nout;
	/* what came in: bytes of a record, fds not yet taken */
	uint8_t in[sizeof(KdMsg)];
	size_t nin;
	int fds[MAX_FDS], nfds;
	/* the scanout as the helper said (thread), the size last sent (core) */
	int w, h;
	SDL_AtomicInt sw, sh;
	int ui_w, ui_h;
} K = { .sock = -1, .wake = { -1, -1 } };

static void closed(int status, const char *line)
{
	Cmd *c = view_cmd(C_CLOSED, strlen(line) + 1);
	c->x = status;
	memcpy(c->data, line, strlen(line) + 1);
	view_post(c);
}

/* ---- the core's input (core's thread) -> our queue ---- */

static void send_msg(uint32_t type, uint32_t a, uint32_t b, uint32_t c, uint32_t d)
{
	KdMsg m = { .type = type, .a = a, .b = b, .c = c, .d = d };
	bool wake;
	SDL_LockMutex(K.lock);
	wake = K.nout == 0;
	/* A helper that reads nothing any more: its input is dropped, the
	 * window goes on. */
	if (K.nout + sizeof(m) <= OUT_MAX) {
		memcpy(K.out + K.nout, &m, sizeof(m));
		K.nout += sizeof(m);
	}
	SDL_UnlockMutex(K.lock);
	if (wake) {
		char ch = 0;
		while (write(K.wake[1], &ch, 1) < 0 && errno == EINTR)
			;
	}
}

static void op_key(unsigned evdev, uint32_t keysym, bool down)
{
	send_msg(KD_KEY, evdev, down, 0, 0);
}

static void op_button(int b, bool down)
{
	switch (b) {
	case BTN_LEFT: send_msg(KD_BUTTON, KD_BTN_LEFT, down, 0, 0); break;
	case BTN_RIGHT: send_msg(KD_BUTTON, KD_BTN_RIGHT, down, 0, 0); break;
	case BTN_MIDDLE: send_msg(KD_BUTTON, KD_BTN_MIDDLE, down, 0, 0); break;
	case BTN_SIDE: send_msg(KD_BUTTON, KD_BTN_SIDE, down, 0, 0); break;
	case BTN_EXTRA: send_msg(KD_BUTTON, KD_BTN_EXTRA, down, 0, 0); break;
	/* the core presses and releases a wheel button per step */
	case BTN_WHEEL_UP:
		if (down)
			send_msg(KD_WHEEL, 1, 0, 0, 0);
		break;
	case BTN_WHEEL_DOWN:
		if (down)
			send_msg(KD_WHEEL, (uint32_t)-1, 0, 0, 0);
		break;
	}
}

static uint32_t scale(int v, int size)
{
	if (size <= 1 || v <= 0)
		return 0;
	if (v >= size - 1)
		return KD_ABS_MAX;
	return (uint32_t)(((int64_t)v * KD_ABS_MAX + (size - 1) / 2) / (size - 1));
}

static void op_abs(int x, int y)
{
	send_msg(KD_ABS, scale(x, SDL_GetAtomicInt(&K.sw)), scale(y, SDL_GetAtomicInt(&K.sh)), 0, 0);
}

static void op_rel(int dx, int dy)
{
}

static void op_ui_info(int w, int h, int mmw, int mmh)
{
	if (w <= 0 || h <= 0 || w > MAX_DIM || h > MAX_DIM || (w == K.ui_w && h == K.ui_h))
		return;
	K.ui_w = w;
	K.ui_h = h;
	send_msg(KD_SIZE, w, h, mmw > 0 ? mmw : 0, mmh > 0 ? mmh : 0);
}

static void op_refresh(int mhz)
{
}

static void op_answer(void *token)
{
}

/* ---- on our thread ---- */

static void drop_fds(void)
{
	for (int i = 0; i < K.nfds; i++)
		close(K.fds[i]);
	K.nfds = 0;
}

static int take_fd(void)
{
	if (!K.nfds)
		return -1;
	int fd = K.fds[0];
	memmove(K.fds, K.fds + 1, sizeof(int) * --K.nfds);
	return fd;
}

/* The virtio-gpu format of a scanout as pixman's (what QEMU maps them
 * to, little endian); 0: unknown. */
static uint32_t pixman_of(uint32_t f)
{
	switch (f) {
	case 1: return PIXFMT(32, PT_ARGB, 8, 8, 8, 8); /* B8G8R8A8: a8r8g8b8 */
	case 2: return PIXFMT(32, PT_ARGB, 0, 8, 8, 8); /* B8G8R8X8: x8r8g8b8 */
	case 3: return PIXFMT(32, PT_BGRA, 8, 8, 8, 8); /* A8R8G8B8: b8g8r8a8 */
	case 4: return PIXFMT(32, PT_BGRA, 0, 8, 8, 8); /* X8R8G8B8: b8g8r8x8 */
	case 67: return PIXFMT(32, PT_ABGR, 8, 8, 8, 8); /* R8G8B8A8: a8b8g8r8 */
	case 68: return PIXFMT(32, PT_RGBA, 0, 8, 8, 8); /* X8B8G8R8: r8g8b8x8 */
	case 121: return PIXFMT(32, PT_RGBA, 8, 8, 8, 8); /* A8B8G8R8: r8g8b8a8 */
	case 134: return PIXFMT(32, PT_ABGR, 0, 8, 8, 8); /* R8G8B8X8: x8b8g8r8 */
	}
	return 0;
}

static void handle(const KdMsg *m)
{
	switch (m->type) {
	case KD_HELLO:
		if (m->a != KD_VERSION)
			fprintf(stderr, "warning: the display speaks version %u, this viewer %d\n", m->a, KD_VERSION);
		break;
	case KD_SCANOUT: {
		int fd = take_fd();
		uint32_t fmt = pixman_of(m->e);
		if (m->a != 0 || fd < 0) {
			if (fd >= 0)
				close(fd);
			break;
		}
		if (!fmt || !m->b || !m->c || m->b > MAX_DIM || m->c > MAX_DIM || m->d < m->b * 4 ||
			m->d > (uint32_t)MAX_DIM * 4) {
			fprintf(stderr, "warning: cannot show the frame · format %u, %ux%u stride %u\n", m->e, m->b, m->c,
				m->d);
			close(fd);
			break;
		}
		K.w = (int)m->b;
		K.h = (int)m->c;
		SDL_SetAtomicInt(&K.sw, K.w);
		SDL_SetAtomicInt(&K.sh, K.h);
		Cmd *c = view_cmd(C_SCANOUT_MAP, 0);
		c->nfd = 1;
		c->fd[0] = fd;
		c->off = 0;
		c->w = K.w;
		c->h = K.h;
		c->stride = m->d;
		c->fmt = fmt;
		view_post(c);
		break;
	}
	case KD_UPDATE: {
		if (m->a != 0 || !K.w)
			break;
		/* clipped to the scanout */
		int x = (int)SDL_min(m->b, (uint32_t)K.w), y = (int)SDL_min(m->c, (uint32_t)K.h);
		int w = (int)SDL_min(m->d, (uint32_t)(K.w - x)), h = (int)SDL_min(m->e, (uint32_t)(K.h - y));
		if (w <= 0 || h <= 0)
			break;
		Cmd *c = view_cmd(C_UPDATE_MAP, 0);
		c->x = x;
		c->y = y;
		c->w = w;
		c->h = h;
		view_post(c);
		break;
	}
	case KD_DISABLE:
		if (m->a == 0)
			view_post(view_cmd(C_DISABLE, 0));
		break;
	}
}

/* Reads what is there; false: the connection ended (line set). */
static bool read_some(char *line, size_t n)
{
	union {
		struct cmsghdr h;
		char buf[CMSG_SPACE(sizeof(int) * MAX_FDS)];
	} cm;
	uint8_t buf[4096];
	struct iovec iov = { buf, sizeof(buf) };
	struct msghdr mh = { .msg_iov = &iov, .msg_iovlen = 1, .msg_control = cm.buf, .msg_controllen = sizeof(cm.buf) };
	ssize_t r = recvmsg(K.sock, &mh, 0);
	if (r < 0) {
		if (errno == EINTR || errno == EAGAIN || errno == EWOULDBLOCK)
			return true;
		snprintf(line, n, "closed the display · %s", strerror(errno));
		return false;
	}
	for (struct cmsghdr *h = CMSG_FIRSTHDR(&mh); h; h = CMSG_NXTHDR(&mh, h)) {
		if (h->cmsg_level != SOL_SOCKET || h->cmsg_type != SCM_RIGHTS)
			continue;
		int nf = (int)((h->cmsg_len - CMSG_LEN(0)) / sizeof(int));
		int *fd = (int *)CMSG_DATA(h);
		for (int i = 0; i < nf; i++) {
			fcntl(fd[i], F_SETFD, FD_CLOEXEC);
			if (K.nfds < MAX_FDS)
				K.fds[K.nfds++] = fd[i];
			else
				close(fd[i]);
		}
	}
	if (r == 0) {
		snprintf(line, n, "closed the display · the machine stopped");
		return false;
	}
	for (ssize_t i = 0; i < r;) {
		size_t k = SDL_min(sizeof(KdMsg) - K.nin, (size_t)(r - i));
		memcpy(K.in + K.nin, buf + i, k);
		K.nin += k;
		i += k;
		if (K.nin == sizeof(KdMsg)) {
			KdMsg m;
			memcpy(&m, K.in, sizeof(m));
			K.nin = 0;
			handle(&m);
		}
	}
	return true;
}

/* Writes what is queued, as far as the socket takes it; false: broken. */
static bool write_some(void)
{
	char buf[64];
	while (read(K.wake[0], buf, sizeof(buf)) > 0)
		;
	SDL_LockMutex(K.lock);
	int err = 0;
	size_t done = 0;
	while (done < K.nout) {
		ssize_t w = send(K.sock, K.out + done, K.nout - done, 0);
		if (w < 0) {
			if (errno == EINTR)
				continue;
			if (errno != EAGAIN && errno != EWOULDBLOCK)
				err = errno;
			break;
		}
		done += (size_t)w;
	}
	memmove(K.out, K.out + done, K.nout - done);
	K.nout -= done;
	SDL_UnlockMutex(K.lock);
	errno = err;
	return !err;
}

static bool pending(void)
{
	SDL_LockMutex(K.lock);
	bool p = K.nout > 0;
	SDL_UnlockMutex(K.lock);
	return p;
}

static int run(void *d)
{
	char line[512] = "";
	for (;;) {
		if (K.stop) {
			/* the last input (released keys) goes out, briefly */
			for (int i = 0; i < 20 && pending(); i++) {
				struct pollfd p = { K.sock, POLLOUT, 0 };
				if (poll(&p, 1, 50) < 0 && errno != EINTR)
					break;
				if (!write_some())
					break;
			}
			return 0;
		}
		struct pollfd p[2] = { { K.sock, POLLIN | (pending() ? POLLOUT : 0), 0 }, { K.wake[0], POLLIN, 0 } };
		int r = poll(p, 2, 500);
		if (r < 0) {
			if (errno == EINTR)
				continue;
			snprintf(line, sizeof(line), "closed the display · poll: %s", strerror(errno));
			break;
		}
		if (K.stop)
			continue;
		if ((p[1].revents & POLLIN) || (p[0].revents & POLLOUT)) {
			if (!write_some()) {
				snprintf(line, sizeof(line), "closed the display · %s", strerror(errno));
				break;
			}
		}
		if (p[0].revents & (POLLIN | POLLHUP | POLLERR))
			if (!read_some(line, sizeof(line)))
				break;
	}
	drop_fds();
	if (!K.stop)
		closed(0, line);
	return 0;
}

static bool op_start(void)
{
	K.lock = SDL_CreateMutex();
	K.out = SDL_malloc(OUT_MAX);
	if (!K.lock || !K.out || pipe(K.wake) < 0) {
		fprintf(stderr, "error: %s\n", strerror(errno));
		return false;
	}
	for (int i = 0; i < 2; i++) {
		fcntl(K.wake[i], F_SETFL, fcntl(K.wake[i], F_GETFL) | O_NONBLOCK);
		fcntl(K.wake[i], F_SETFD, FD_CLOEXEC);
	}
	struct sockaddr_un sa = { .sun_family = AF_UNIX };
	if (strlen(source_args.host) >= sizeof(sa.sun_path)) {
		fprintf(stderr, "error: the socket path is too long · %s\n", source_args.host);
		return false;
	}
	strcpy(sa.sun_path, source_args.host);
	K.sock = socket(AF_UNIX, SOCK_STREAM, 0);
	if (K.sock < 0 || connect(K.sock, (struct sockaddr *)&sa, sizeof(sa)) < 0) {
		fprintf(stderr, "error: no display on %s · %s\n", source_args.host, strerror(errno));
		return false;
	}
	fcntl(K.sock, F_SETFD, FD_CLOEXEC);
	fcntl(K.sock, F_SETFL, fcntl(K.sock, F_GETFL) | O_NONBLOCK);
#ifdef SO_NOSIGPIPE
	int one = 1;
	setsockopt(K.sock, SOL_SOCKET, SO_NOSIGPIPE, &one, sizeof(one));
#endif
	Cmd *a = view_cmd(C_ABS, 0);
	a->flag = true;
	view_post(a);
	K.thread = SDL_CreateThread(run, "krun", NULL);
	return K.thread != NULL;
}

static void op_stop(void)
{
	if (!K.thread)
		return;
	K.stop = true;
	char b = 0;
	while (write(K.wake[1], &b, 1) < 0 && errno == EINTR)
		;
	SDL_WaitThread(K.thread, NULL);
	K.thread = NULL;
}

const SourceOps src_krun = {
	.name = "krun",
	.start = op_start,
	.key = op_key,
	.button = op_button,
	.abs = op_abs,
	.rel = op_rel,
	.ui_info = op_ui_info,
	.refresh = op_refresh,
	.answer = op_answer,
	.clipboard = NULL,
	.stop = op_stop,
};
