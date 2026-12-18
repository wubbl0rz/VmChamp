//go:build krun && darwin && arm64

package main

// The vm's screen (libkrun's virtio-gpu, 2D) and its keyboard and tablet
// (virtio-input), for vmchamp-gpuview: internal/krun/display.go serves them
// on the display socket. libkrun calls the display callbacks on its gpu
// thread; they only copy numbers under a lock and wake the server through
// a pipe, so the guest never waits for the viewer. libkrun writes each
// frame straight into shared memory that the viewer maps.

/*
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>
#include <libkrun.h>
#include <libkrun_display.h>
#include <libkrun_input.h>

#define KD_SCANOUTS 16

typedef struct {
	uint64_t gen;
	int on;
	uint32_t w, h, stride, format;
	uint32_t dx, dy, dw, dh; // damage not taken yet
} kd_state;

static pthread_mutex_t kd_mu = PTHREAD_MUTEX_INITIALIZER;
static kd_state kd_st[KD_SCANOUTS];
static int kd_fd[KD_SCANOUTS] = { -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1, -1 };
static uint8_t *kd_mem[KD_SCANOUTS];
static size_t kd_size[KD_SCANOUTS];
static uint64_t kd_gens;
static unsigned kd_shm_n;
static int kd_wake[2] = { -1, -1 };
static char kd_prefix[16];

static void kd_kick(void)
{
	char c = 1;
	(void)write(kd_wake[1], &c, 1); // a full pipe wakes the server too
}

static void kd_damage(uint32_t id, uint32_t x, uint32_t y, uint32_t w, uint32_t h)
{
	kd_state *s = &kd_st[id];
	if (!w || !h)
		return;
	if (!s->dw || !s->dh) {
		s->dx = x, s->dy = y, s->dw = w, s->dh = h;
		return;
	}
	uint32_t x0 = s->dx < x ? s->dx : x, y0 = s->dy < y ? s->dy : y;
	uint32_t x1 = s->dx + s->dw > x + w ? s->dx + s->dw : x + w;
	uint32_t y1 = s->dy + s->dh > y + h ? s->dy + s->dh : y + h;
	s->dx = x0, s->dy = y0, s->dw = x1 - x0, s->dh = y1 - y0;
}

// A new shared memory object of size bytes, mapped: its fd, or -1.
static int kd_shm(size_t size, uint8_t **mem)
{
	char name[32];
	int fd = -1;
	for (int tries = 0; fd < 0 && tries < 8; tries++) {
		snprintf(name, sizeof(name), "%s%d.%u", kd_prefix, (int)getpid(), kd_shm_n++);
		fd = shm_open(name, O_RDWR | O_CREAT | O_EXCL, 0600);
		if (fd < 0 && errno != EEXIST)
			break;
	}
	if (fd < 0) {
		fprintf(stderr, "vmchamp-krun: display: shm_open: %s\n", strerror(errno));
		return -1;
	}
	shm_unlink(name);
	if (ftruncate(fd, (off_t)size) < 0) {
		fprintf(stderr, "vmchamp-krun: display: ftruncate: %s\n", strerror(errno));
		close(fd);
		return -1;
	}
	void *p = mmap(NULL, size, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
	if (p == MAP_FAILED) {
		fprintf(stderr, "vmchamp-krun: display: mmap: %s\n", strerror(errno));
		close(fd);
		return -1;
	}
	*mem = p;
	return fd;
}

static int32_t kd_configure(void *inst, uint32_t id, uint32_t dw, uint32_t dh, uint32_t w, uint32_t h, uint32_t format)
{
	(void)inst, (void)dw, (void)dh;
	if (id >= KD_SCANOUTS)
		return KRUN_DISPLAY_ERR_INVALID_SCANOUT_ID;
	if (!w || !h || w > 16384 || h > 16384)
		return KRUN_DISPLAY_ERR_INVALID_PARAM;
	size_t size = (size_t)w * h * 4;
	uint8_t *mem;
	int fd = kd_shm(size, &mem);
	if (fd < 0)
		return KRUN_DISPLAY_ERR_INTERNAL;
	pthread_mutex_lock(&kd_mu);
	int old = kd_fd[id];
	uint8_t *oldmem = kd_mem[id];
	size_t oldsize = kd_size[id];
	kd_fd[id] = fd, kd_mem[id] = mem, kd_size[id] = size;
	kd_st[id] = (kd_state){ .gen = ++kd_gens, .on = 1, .w = w, .h = h, .stride = w * 4, .format = format };
	pthread_mutex_unlock(&kd_mu);
	if (old >= 0) {
		munmap(oldmem, oldsize);
		close(old);
	}
	kd_kick();
	return 0;
}

static int32_t kd_disable(void *inst, uint32_t id)
{
	(void)inst;
	if (id >= KD_SCANOUTS)
		return KRUN_DISPLAY_ERR_INVALID_SCANOUT_ID;
	pthread_mutex_lock(&kd_mu);
	kd_st[id].on = 0;
	kd_st[id].dw = kd_st[id].dh = 0;
	pthread_mutex_unlock(&kd_mu);
	kd_kick();
	return 0;
}

// One frame buffer per scanout, the shared memory: libkrun writes a frame
// into it, the viewer reads what it paints (latest wins).
static int32_t kd_alloc(void *inst, uint32_t id, uint8_t **buf, size_t *size)
{
	(void)inst;
	if (id >= KD_SCANOUTS || !kd_mem[id]) // only this thread changes kd_mem
		return KRUN_DISPLAY_ERR_INVALID_SCANOUT_ID;
	*buf = kd_mem[id];
	*size = kd_size[id];
	return 0;
}

static int32_t kd_present(void *inst, uint32_t id, uint32_t frame, const struct krun_rect *d)
{
	(void)inst, (void)frame;
	if (id >= KD_SCANOUTS)
		return KRUN_DISPLAY_ERR_INVALID_SCANOUT_ID;
	pthread_mutex_lock(&kd_mu);
	if (d)
		kd_damage(id, d->x, d->y, d->width, d->height);
	else
		kd_damage(id, 0, 0, kd_st[id].w, kd_st[id].h);
	pthread_mutex_unlock(&kd_mu);
	kd_kick();
	return 0;
}

static void kd_take(kd_state out[KD_SCANOUTS])
{
	pthread_mutex_lock(&kd_mu);
	memcpy(out, kd_st, sizeof(kd_st));
	for (int i = 0; i < KD_SCANOUTS; i++)
		kd_st[i].dw = kd_st[i].dh = 0;
	pthread_mutex_unlock(&kd_mu);
}

// A new fd of scanout id's memory if its generation is still gen, else -1.
static int kd_dup(int id, uint64_t gen)
{
	int fd = -1;
	pthread_mutex_lock(&kd_mu);
	if (id >= 0 && id < KD_SCANOUTS && kd_st[id].gen == gen && kd_fd[id] >= 0)
		fd = fcntl(kd_fd[id], F_DUPFD_CLOEXEC, 0);
	pthread_mutex_unlock(&kd_mu);
	return fd;
}

// ---- input: a keyboard and a tablet ----

#define KD_QUEUE 4096
enum { EV_SYN_ = 0, EV_KEY_ = 1, EV_REL_ = 2, EV_ABS_ = 3 };

typedef struct {
	int tablet;
	int pipe[2];
	pthread_mutex_t mu;
	struct krun_input_event q[KD_QUEUE];
	int head, tail;
} kd_dev;

static kd_dev kd_kbd = { .pipe = { -1, -1 }, .mu = PTHREAD_MUTEX_INITIALIZER };
static kd_dev kd_tab = { .tablet = 1, .pipe = { -1, -1 }, .mu = PTHREAD_MUTEX_INITIALIZER };

// kd_push queues n events as one report (a SYN_REPORT follows), or none
// when they do not fit: a guest that reads nothing loses input, not memory.
static void kd_push(kd_dev *d, const struct krun_input_event *ev, int n)
{
	pthread_mutex_lock(&d->mu);
	int used = (d->tail - d->head + KD_QUEUE) % KD_QUEUE;
	if (used + n + 1 < KD_QUEUE) {
		for (int i = 0; i <= n; i++) {
			d->q[d->tail] = i < n ? ev[i] : (struct krun_input_event){ EV_SYN_, 0, 0 };
			d->tail = (d->tail + 1) % KD_QUEUE;
		}
	}
	pthread_mutex_unlock(&d->mu);
	char c = 1;
	(void)write(d->pipe[1], &c, 1);
}

static int32_t kd_in_create(void **inst, const void *ud, const void *r)
{
	(void)r;
	*inst = (void *)ud;
	return 0;
}
static int kd_in_efd(void *inst) { return ((kd_dev *)inst)->pipe[0]; }
static int32_t kd_in_next(void *inst, struct krun_input_event *ev)
{
	kd_dev *d = inst;
	int got = 0;
	pthread_mutex_lock(&d->mu);
	if (d->head != d->tail) {
		*ev = d->q[d->head];
		d->head = (d->head + 1) % KD_QUEUE;
		got = 1;
	}
	pthread_mutex_unlock(&d->mu);
	if (!got) {
		char b[64];
		while (read(d->pipe[0], b, sizeof(b)) > 0) {
		}
	}
	return got;
}
static int32_t kd_in_name(void *inst, uint8_t *b, size_t n)
{
	const char *s = ((kd_dev *)inst)->tablet ? "vmchamp tablet" : "vmchamp keyboard";
	size_t l = strlen(s);
	if (l > n)
		l = n;
	memcpy(b, s, l);
	return (int32_t)l;
}
static int32_t kd_in_serial(void *inst, uint8_t *b, size_t n) { (void)inst, (void)b, (void)n; return 0; }
static int32_t kd_in_ids(void *inst, struct krun_input_device_ids *ids)
{
	ids->bustype = 6; // BUS_VIRTUAL
	ids->vendor = 0x1af4;
	ids->product = ((kd_dev *)inst)->tablet ? 2 : 1;
	ids->version = 1;
	return 0;
}
static void kd_bit(uint8_t *b, size_t n, int bit)
{
	if ((size_t)(bit / 8) < n)
		b[bit / 8] |= 1 << (bit % 8);
}
// The bitmap's length in bytes: up to its highest bit.
static int32_t kd_len(const uint8_t *b, size_t n)
{
	while (n > 0 && !b[n - 1])
		n--;
	return (int32_t)n;
}
static int32_t kd_in_caps(void *inst, uint8_t type, uint8_t *b, size_t n)
{
	kd_dev *d = inst;
	memset(b, 0, n);
	if (!d->tablet) {
		if (type == EV_KEY_)
			for (int k = 1; k < 256; k++)
				kd_bit(b, n, k);
	} else if (type == EV_KEY_) {
		for (int k = 0x110; k <= 0x114; k++) // BTN_LEFT … BTN_EXTRA
			kd_bit(b, n, k);
	} else if (type == EV_REL_) {
		kd_bit(b, n, 6); // REL_HWHEEL
		kd_bit(b, n, 8); // REL_WHEEL
	} else if (type == EV_ABS_) {
		kd_bit(b, n, 0); // ABS_X
		kd_bit(b, n, 1); // ABS_Y
	}
	return kd_len(b, n);
}
static int32_t kd_in_abs(void *inst, uint8_t axis, struct krun_input_absinfo *a)
{
	(void)inst, (void)axis;
	memset(a, 0, sizeof(*a));
	a->min = 0;
	a->max = 32767;
	return 0;
}
static int32_t kd_in_props(void *inst, uint8_t *b, size_t n) { (void)inst; memset(b, 0, n); return 0; }

static int32_t kd_add_input(uint32_t ctx, kd_dev *d)
{
	if (pipe(d->pipe) < 0)
		return -errno;
	fcntl(d->pipe[0], F_SETFL, O_NONBLOCK);
	fcntl(d->pipe[1], F_SETFL, O_NONBLOCK);
	static struct krun_input_config cfg[2];
	static struct krun_input_event_provider ev[2];
	int i = d->tablet;
	memset(&cfg[i], 0, sizeof(cfg[i]));
	memset(&ev[i], 0, sizeof(ev[i]));
	cfg[i].features = KRUN_INPUT_CONFIG_FEATURE_QUERY;
	cfg[i].create_userdata = d;
	cfg[i].create = kd_in_create;
	cfg[i].vtable.query_device_name = kd_in_name;
	cfg[i].vtable.query_serial_name = kd_in_serial;
	cfg[i].vtable.query_device_ids = kd_in_ids;
	cfg[i].vtable.query_event_capabilities = kd_in_caps;
	cfg[i].vtable.query_abs_info = kd_in_abs;
	cfg[i].vtable.query_properties = kd_in_props;
	ev[i].features = KRUN_INPUT_EVENT_PROVIDER_FEATURE_QUEUE;
	ev[i].create_userdata = d;
	ev[i].create = kd_in_create;
	ev[i].vtable.get_ready_efd = kd_in_efd;
	ev[i].vtable.next_event = kd_in_next;
	return krun_add_input_device(ctx, &cfg[i], sizeof(cfg[i]), &ev[i], sizeof(ev[i]));
}

static void kd_key(uint16_t code, int down)
{
	struct krun_input_event e = { EV_KEY_, code, (uint32_t)down };
	kd_push(&kd_kbd, &e, 1);
}
static void kd_abs(uint32_t x, uint32_t y)
{
	struct krun_input_event e[2] = { { EV_ABS_, 0, x }, { EV_ABS_, 1, y } };
	kd_push(&kd_tab, e, 2);
}
static void kd_button(int b, int down)
{
	struct krun_input_event e = { EV_KEY_, (uint16_t)(0x110 + b), (uint32_t)down };
	kd_push(&kd_tab, &e, 1);
}
static void kd_wheel(int32_t dy, int32_t dx)
{
	struct krun_input_event e[2];
	int n = 0;
	if (dy)
		e[n++] = (struct krun_input_event){ EV_REL_, 8, (uint32_t)dy };
	if (dx)
		e[n++] = (struct krun_input_event){ EV_REL_, 6, (uint32_t)dx };
	if (n)
		kd_push(&kd_tab, e, n);
}

static int kd_wake_fd(void) { return kd_wake[0]; }

static int32_t kd_setup(uint32_t ctx, uint32_t w, uint32_t h, const char *prefix)
{
	snprintf(kd_prefix, sizeof(kd_prefix), "%s", prefix);
	if (pipe(kd_wake) < 0)
		return -errno;
	fcntl(kd_wake[1], F_SETFL, O_NONBLOCK);
	fcntl(kd_wake[0], F_SETFD, FD_CLOEXEC);
	fcntl(kd_wake[1], F_SETFD, FD_CLOEXEC);
	int32_t r = krun_set_gpu_options(ctx, 0);
	if (r < 0)
		return r;
	r = krun_add_display(ctx, w, h);
	if (r < 0)
		return r;
	static struct krun_display_backend be;
	memset(&be, 0, sizeof(be));
	be.features = KRUN_DISPLAY_FEATURE_BASIC_FRAMEBUFFER;
	be.vtable.basic_framebuffer.configure_scanout = kd_configure;
	be.vtable.basic_framebuffer.disable_scanout = kd_disable;
	be.vtable.basic_framebuffer.alloc_frame = kd_alloc;
	be.vtable.basic_framebuffer.present_frame = kd_present;
	r = krun_set_display_backend(ctx, &be, sizeof(be));
	if (r < 0)
		return r;
	r = kd_add_input(ctx, &kd_kbd);
	if (r < 0)
		return r;
	return kd_add_input(ctx, &kd_tab);
}
*/
import "C"

import (
	"errors"
	"net"
	"os"
	"unsafe"

	"github.com/wubbl0rz/VmChamp/internal/krun"
)

// screen is the C side above, for krun.ServeDisplay.
type screen struct {
	ctx     C.uint32_t
	changed *os.File
}

// addDisplay gives the vm d's screen, keyboard and tablet.
func addDisplay(ctx C.uint32_t, d *krun.Display) (*screen, error) {
	p := C.CString(krun.ShmPrefix)
	defer C.free(unsafe.Pointer(p))
	if err := check("display", C.kd_setup(ctx, C.uint32_t(d.Width), C.uint32_t(d.Height), p)); err != nil {
		return nil, err
	}
	return &screen{ctx: ctx, changed: os.NewFile(uintptr(C.kd_wake_fd()), "display")}, nil
}

// serve serves the display socket at path.
func (s *screen) serve(path string) (net.Listener, error) {
	l, err := krun.Listen(path)
	if err != nil {
		return nil, err
	}
	go krun.ServeDisplay(l.(*net.UnixListener), s)
	return l, nil
}

func (s *screen) Take() [krun.MaxScanouts]krun.Scanout {
	var st [C.KD_SCANOUTS]C.kd_state
	C.kd_take(&st[0])
	var out [krun.MaxScanouts]krun.Scanout
	for i, c := range st {
		out[i] = krun.Scanout{
			Gen: uint64(c.gen), On: c.on != 0,
			W: uint32(c.w), H: uint32(c.h), Stride: uint32(c.stride), Format: uint32(c.format),
			Damage: krun.Rect{X: uint32(c.dx), Y: uint32(c.dy), W: uint32(c.dw), H: uint32(c.dh)},
		}
	}
	return out
}

func (s *screen) Mem(i int, gen uint64) (*os.File, error) {
	fd := C.kd_dup(C.int(i), C.uint64_t(gen))
	if fd < 0 {
		return nil, errors.New("scanout configured anew")
	}
	return os.NewFile(uintptr(fd), "frame"), nil
}

func (s *screen) Changed() *os.File { return s.changed }

func (s *screen) Key(code uint16, down bool) { C.kd_key(C.uint16_t(code), cbool(down)) }
func (s *screen) Abs(x, y uint32)            { C.kd_abs(C.uint32_t(x), C.uint32_t(y)) }
func (s *screen) Button(b int, down bool)    { C.kd_button(C.int(b), cbool(down)) }
func (s *screen) Wheel(dy, dx int32)         { C.kd_wheel(C.int32_t(dy), C.int32_t(dx)) }

// Resize asks the guest for a w x h display (libkrun-display-resize.patch).
func (s *screen) Resize(w, h uint32) {
	if w == 0 || h == 0 {
		return
	}
	resizeDisplay(s.ctx, w, h)
}

func cbool(b bool) C.int {
	if b {
		return 1
	}
	return 0
}
