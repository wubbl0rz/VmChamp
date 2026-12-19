// SPDX-License-Identifier: GPL-3.0-or-later
/*
 * vmchamp-gpuview's source for vm machines: QEMU's D-Bus display
 * (-display dbus,p2p=on), the interface of QEMU's ui/dbus-display1.xml
 * (QEMU 11.1).
 *
 * --fd N is our end of a socketpair whose other end vmchamp already handed
 * to QEMU over QMP (getfd + add_client protocol=@dbus-display). On it we
 * are the D-Bus client (QEMU authenticates as the server); we open a
 * second socketpair for the listener and give it to
 * Console_0.RegisterListener, then QEMU calls us: Scanout/Update (pixels
 * in the message), Listener.Unix.Map (a shared memfd) and
 * Listener.Unix.ScanoutDMABUF2 (the guest GPU buffer as a dmabuf). Keys
 * and mouse go back as Keyboard/Mouse calls, the window size as
 * Console.SetUIInfo, the monitor's refresh rate as SetRefreshRate.
 *
 * GLib's GDBus, linked statically, on a thread of its own with its own
 * main context: everything here runs there, except the ops (the core's
 * thread), which only send (GDBusConnection is thread-safe).
 */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <stdio.h>
#include <string.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <unistd.h>

#include <gio/gio.h>
#include <gio/gunixfdlist.h>

#include "view.h"
#include "bounds.h"

#define CONSOLE_PATH "/org/qemu/Display1/Console_0"
#define LISTENER_PATH "/org/qemu/Display1/Listener"
#define IF_CONSOLE "org.qemu.Display1.Console"
#define IF_KEYBOARD "org.qemu.Display1.Keyboard"
#define IF_MOUSE "org.qemu.Display1.Mouse"
#define IF_MAP "org.qemu.Display1.Listener.Unix.Map"
#define IF_DMABUF2 "org.qemu.Display1.Listener.Unix.ScanoutDMABUF2"

static struct {
	GMainContext *ctx;
	GMainLoop *loop;
	GThread *thread;
	GDBusConnection *conn, *lconn;
	GDBusNodeInfo *node;
	gboolean closed_said;
	gboolean answer_at_paint;
} D;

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

static void closed(int status, const char *line)
{
	Cmd *c = view_cmd(C_CLOSED, strlen(line) + 1);
	c->x = status;
	memcpy(c->data, line, strlen(line) + 1);
	view_post(c);
}

/* ---- calls to QEMU (from the core's thread) ---- */

static void call(const char *iface, const char *method, GVariant *args)
{
	if (!D.conn || g_dbus_connection_is_closed(D.conn)) {
		if (args)
			g_variant_unref(g_variant_ref_sink(args));
		return;
	}
	/* No callback: sent with NO_REPLY_EXPECTED, in order. */
	g_dbus_connection_call(D.conn, NULL, CONSOLE_PATH, iface, method, args, NULL, G_DBUS_CALL_FLAGS_NONE, -1,
		NULL, NULL, NULL);
}

static void op_key(unsigned evdev, uint32_t keysym, bool down)
{
	if (evdev >= qnum_from_linux_len || !qnum_from_linux[evdev])
		return;
	call(IF_KEYBOARD, down ? "Press" : "Release", g_variant_new("(u)", (guint32)qnum_from_linux[evdev]));
}

static void op_button(int b, bool down)
{
	call(IF_MOUSE, down ? "Press" : "Release", g_variant_new("(u)", (guint32)b));
}

static void op_abs(int x, int y)
{
	call(IF_MOUSE, "SetAbsPosition", g_variant_new("(uu)", (guint32)x, (guint32)y));
}

static void op_rel(int dx, int dy)
{
	call(IF_MOUSE, "RelMotion", g_variant_new("(ii)", dx, dy));
}

static void op_ui_info(int w, int h, int mmw, int mmh)
{
	call(IF_CONSOLE, "SetUIInfo", g_variant_new("(qqiiuu)", (guint16)MIN(mmw, 65535), (guint16)MIN(mmh, 65535), 0, 0,
		(guint32)w, (guint32)h));
}

/* An older QEMU has no SetRefreshRate: its error answer goes unread. */
static void op_refresh(int mhz)
{
	call(IF_CONSOLE, "SetRefreshRate", g_variant_new("(u)", (guint32)mhz));
}

/* QEMU holds the guest until an UpdateDMABUF is answered. */
static void op_answer(void *token)
{
	g_dbus_method_invocation_return_value(token, NULL);
}

/* ---- the listener: QEMU's calls (on our thread) ---- */

static int take_fd(GDBusMethodInvocation *inv, gint32 idx)
{
	GUnixFDList *l = g_dbus_message_get_unix_fd_list(g_dbus_method_invocation_get_message(inv));
	if (!l || idx < 0 || idx >= g_unix_fd_list_get_length(l))
		return -1;
	return g_unix_fd_list_get(l, idx, NULL); /* a dup, ours to close */
}

static gboolean bad_size(guint32 w, guint32 h, gsize stride, guint32 fmt)
{
	return w == 0 || h == 0 || w > MAX_DIM || h > MAX_DIM || stride < (gsize)w * ((fmt >> 24) / 8) ||
		stride > (gsize)MAX_DIM * 16;
}

/* A damage rect from QEMU: its numbers in 0..MAX_DIM. */
static void damage_clamp(Cmd *cm)
{
	cm->x = clamp_dim(cm->x);
	cm->y = clamp_dim(cm->y);
	cm->w = clamp_dim(cm->w);
	cm->h = clamp_dim(cm->h);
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
			Cmd *cm = view_cmd(C_SCANOUT_MEM, (size_t)stride * h);
			cm->w = w;
			cm->h = h;
			cm->stride = stride;
			cm->fmt = fmt;
			memcpy(cm->data, src, cm->len);
			view_post(cm);
		}
		g_variant_unref(a);
	} else if (g_str_equal(m, "Update")) {
		gint32 x, y, w, h;
		guint32 stride, fmt;
		GVariant *a;
		gsize n;
		g_variant_get(p, "(iiiiuu@ay)", &x, &y, &w, &h, &stride, &fmt, &a);
		const guint8 *src = g_variant_get_fixed_array(a, &n, 1);
		gsize bpp = (fmt >> 24) / 8;
		if (w > 0 && h > 0 && rect_in(x, y, w, h, MAX_DIM, MAX_DIM) && stride >= (guint32)w * bpp &&
			n >= (gsize)stride * (h - 1) + (gsize)w * bpp) {
			Cmd *cm = view_cmd(C_UPDATE_MEM, (size_t)w * bpp * h);
			cm->x = x;
			cm->y = y;
			cm->w = w;
			cm->h = h;
			cm->stride = w * bpp; /* packed rows */
			cm->fmt = fmt;
			for (int r = 0; r < h; r++)
				memcpy(cm->data + (size_t)r * w * bpp, src + (size_t)r * stride, (size_t)w * bpp);
			view_post(cm);
		}
		g_variant_unref(a);
	} else if (g_str_equal(m, "ScanoutMap")) {
		gint32 idx;
		guint32 off, w, h, stride, fmt;
		g_variant_get(p, "(huuuuu)", &idx, &off, &w, &h, &stride, &fmt);
		int fd = take_fd(inv, idx);
		if (fd >= 0 && !bad_size(w, h, stride, fmt)) {
			Cmd *cm = view_cmd(C_SCANOUT_MAP, 0);
			cm->nfd = 1;
			cm->fd[0] = fd;
			cm->off = off;
			cm->w = w;
			cm->h = h;
			cm->stride = stride;
			cm->fmt = fmt;
			view_post(cm);
		} else if (fd >= 0) {
			close(fd);
		}
	} else if (g_str_equal(m, "UpdateMap")) {
		Cmd *cm = view_cmd(C_UPDATE_MAP, 0);
		g_variant_get(p, "(iiii)", &cm->x, &cm->y, &cm->w, &cm->h);
		damage_clamp(cm);
		view_post(cm);
	} else if (g_str_equal(m, "ScanoutDMABUF")) {
		gint32 idx;
		guint32 w, h, stride, fourcc;
		guint64 mod;
		gboolean top;
		g_variant_get(p, "(huuuutb)", &idx, &w, &h, &stride, &fourcc, &mod, &top);
		int fd = take_fd(inv, idx);
		if (fd >= 0 && w > 0 && h > 0 && w <= MAX_DIM && h <= MAX_DIM) {
			Cmd *cm = view_cmd(C_SCANOUT_DMABUF, 0);
			cm->nfd = 1;
			cm->fd[0] = fd;
			cm->planes = 1;
			cm->strides[0] = stride;
			cm->fourcc = fourcc;
			cm->bw = cm->w = w;
			cm->bh = cm->h = h;
			cm->mod = mod;
			cm->flag = top;
			view_post(cm);
		} else if (fd >= 0) {
			close(fd);
		}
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
			nstr >= planes && w > 0 && h > 0 && bw <= MAX_DIM && bh <= MAX_DIM && rect_in(x, y, w, h, bw, bh)) {
			Cmd *cm = view_cmd(C_SCANOUT_DMABUF, 0);
			cm->nfd = got;
			memcpy(cm->fd, fds, sizeof(int) * got);
			cm->planes = planes;
			memcpy(cm->offs, offs, sizeof(guint32) * planes);
			memcpy(cm->strides, strs, sizeof(guint32) * planes);
			cm->fourcc = fourcc;
			cm->bw = bw;
			cm->bh = bh;
			cm->x = x;
			cm->y = y;
			cm->w = w;
			cm->h = h;
			cm->mod = mod;
			cm->flag = top;
			view_post(cm);
		} else {
			for (int i = 0; i < got; i++)
				close(fds[i]);
		}
		g_variant_unref(fdv);
		g_variant_unref(offv);
		g_variant_unref(strv);
	} else if (g_str_equal(m, "UpdateDMABUF")) {
		Cmd *cm = view_cmd(C_UPDATE_DMABUF, 0);
		g_variant_get(p, "(iiii)", &cm->x, &cm->y, &cm->w, &cm->h);
		damage_clamp(cm);
		/* QEMU holds the guest until the answer. By default it goes at
		 * once, from here: the buffer is imported already (at its
		 * scanout, the GL texture shows the guest's memory), so the guest
		 * keeps the pace of its own vblank (its refresh is the monitor's)
		 * and a slow paint here never costs it a frame.
		 * VMCHAMP_GPUVIEW_ANSWER=paint: the core answers after the paint
		 * (op_answer). */
		if (!D.answer_at_paint) {
			view_post(cm);
			g_dbus_method_invocation_return_value(inv, NULL);
			return;
		}
		cm->token = inv;
		view_post(cm);
		return;
	} else if (g_str_equal(m, "Disable")) {
		view_post(view_cmd(C_DISABLE, 0));
	} else if (g_str_equal(m, "MouseSet")) {
		Cmd *cm = view_cmd(C_MOUSE_SET, 0);
		gint32 on;
		g_variant_get(p, "(iii)", &cm->x, &cm->y, &on);
		cm->flag = on != 0;
		view_post(cm);
	} else if (g_str_equal(m, "CursorDefine")) {
		gint32 w, h, hx, hy;
		GVariant *a;
		gsize n;
		g_variant_get(p, "(iiii@ay)", &w, &h, &hx, &hy, &a);
		const guint8 *src = g_variant_get_fixed_array(a, &n, 1);
		if (w > 0 && h > 0 && w <= 512 && h <= 512 && n >= (gsize)w * h * 4) {
			/* ARGB words, host endian: B G R A bytes. */
			Cmd *cm = view_cmd(C_CURSOR, (size_t)w * h * 4);
			cm->w = w;
			cm->h = h;
			cm->x = CLAMP(hx, 0, w - 1);
			cm->y = CLAMP(hy, 0, h - 1);
			memcpy(cm->data, src, cm->len);
			view_post(cm);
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

static void post_abs(gboolean abs)
{
	Cmd *c = view_cmd(C_ABS, 0);
	c->flag = abs;
	view_post(c);
}

static void on_abs(GObject *src, GAsyncResult *res, gpointer d)
{
	GVariant *r = g_dbus_connection_call_finish(G_DBUS_CONNECTION(src), res, NULL);
	if (!r)
		return;
	GVariant *v;
	g_variant_get(r, "(v)", &v);
	if (g_variant_is_of_type(v, G_VARIANT_TYPE_BOOLEAN))
		post_abs(g_variant_get_boolean(v));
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
		post_abs(abs);
	g_variant_unref(changed);
}

/* ---- connections ---- */

static void on_closed(GDBusConnection *c, gboolean remote, GError *err, gpointer d)
{
	if (!D.closed_said) /* both connections close */
		closed(0, "closed the display · the machine stopped");
	D.closed_said = TRUE;
}

static void on_listener_conn(GObject *src, GAsyncResult *res, gpointer d)
{
	GError *err = NULL;
	D.lconn = g_dbus_connection_new_finish(res, &err);
	if (!D.lconn) {
		char *l = g_strdup_printf("error: the display listener did not connect · %s", err->message);
		closed(1, l);
		g_free(l);
		g_error_free(err);
		return;
	}
	g_dbus_connection_set_exit_on_close(D.lconn, FALSE);
	g_signal_connect(D.lconn, "closed", G_CALLBACK(on_closed), NULL);
	for (int i = 0; D.node->interfaces[i]; i++) {
		if (!g_dbus_connection_register_object(D.lconn, LISTENER_PATH, D.node->interfaces[i], &listener_vtable, NULL,
			    NULL, &err)) {
			char *l = g_strdup_printf("error: %s", err->message);
			closed(1, l);
			g_free(l);
			g_error_free(err);
			return;
		}
	}
	g_dbus_connection_start_message_processing(D.lconn);
}

static void on_registered(GObject *src, GAsyncResult *res, gpointer d)
{
	GError *err = NULL;
	GVariant *r = g_dbus_connection_call_with_unix_fd_list_finish(G_DBUS_CONNECTION(src), NULL, res, &err);
	if (!r) {
		char *l = g_strdup_printf("error: QEMU refused the display listener · %s", err->message);
		closed(1, l);
		g_free(l);
		g_error_free(err);
		return;
	}
	g_variant_unref(r);
}

/* On our thread: the connections, then the loop. */
static gpointer run(gpointer data)
{
	g_main_context_push_thread_default(D.ctx);
	GError *err = NULL;
	int fd = source_args.fd;
	/* The display connection: QEMU is the server of the D-Bus auth. */
	GSocket *sock = g_socket_new_from_fd(fd, &err);
	if (!sock) {
		char *l = g_strdup_printf("error: --fd %d · %s", fd, err->message);
		closed(1, l);
		g_free(l);
		return NULL;
	}
	GSocketConnection *sc = g_socket_connection_factory_create_connection(sock);
	D.conn = g_dbus_connection_new_sync(G_IO_STREAM(sc), NULL, G_DBUS_CONNECTION_FLAGS_AUTHENTICATION_CLIENT, NULL,
		NULL, &err);
	g_object_unref(sc);
	g_object_unref(sock);
	if (!D.conn) {
		char *l = g_strdup_printf("error: no D-Bus display on fd %d · %s", fd, err->message);
		closed(1, l);
		g_free(l);
		return NULL;
	}
	g_dbus_connection_set_exit_on_close(D.conn, FALSE);
	g_signal_connect(D.conn, "closed", G_CALLBACK(on_closed), NULL);

	/* Mouse mode: absolute with a tablet, relative otherwise. */
	g_dbus_connection_signal_subscribe(D.conn, NULL, "org.freedesktop.DBus.Properties", "PropertiesChanged",
		CONSOLE_PATH, IF_MOUSE, G_DBUS_SIGNAL_FLAGS_NONE, on_props_changed, NULL, NULL);
	g_dbus_connection_call(D.conn, NULL, CONSOLE_PATH, "org.freedesktop.DBus.Properties", "Get",
		g_variant_new("(ss)", IF_MOUSE, "IsAbsolute"), G_VARIANT_TYPE("(v)"), G_DBUS_CALL_FLAGS_NONE, -1, NULL,
		on_abs, NULL);

	/* The listener: a second socketpair, our end a D-Bus client too (QEMU
	 * authenticates as the server once it has the other end). */
	int sp[2];
	if (socketpair(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0, sp) < 0) {
		char *l = g_strdup_printf("error: socketpair · %s", g_strerror(errno));
		closed(1, l);
		g_free(l);
		return NULL;
	}
	D.node = g_dbus_node_info_new_for_xml(listener_xml, NULL);
	GSocket *ls = g_socket_new_from_fd(sp[0], &err);
	if (!ls) {
		closed(1, "error: socketpair");
		return NULL;
	}
	GSocketConnection *lsc = g_socket_connection_factory_create_connection(ls);
	g_dbus_connection_new(G_IO_STREAM(lsc), NULL,
		G_DBUS_CONNECTION_FLAGS_AUTHENTICATION_CLIENT | G_DBUS_CONNECTION_FLAGS_DELAY_MESSAGE_PROCESSING, NULL, NULL,
		on_listener_conn, NULL);
	g_object_unref(lsc);
	g_object_unref(ls);
	GUnixFDList *fdl = g_unix_fd_list_new_from_array(&sp[1], 1); /* takes sp[1] */
	g_dbus_connection_call_with_unix_fd_list(D.conn, NULL, CONSOLE_PATH, IF_CONSOLE, "RegisterListener",
		g_variant_new("(h)", 0), NULL, G_DBUS_CALL_FLAGS_NONE, -1, fdl, NULL, on_registered, NULL);
	g_object_unref(fdl);

	g_main_loop_run(D.loop);
	return NULL;
}

static bool op_start(void)
{
	struct stat st;
	if (fstat(source_args.fd, &st) < 0 || !S_ISSOCK(st.st_mode)) {
		fprintf(stderr, "error: --fd %d is not an open socket\n", source_args.fd);
		return false;
	}
	fcntl(source_args.fd, F_SETFD, FD_CLOEXEC);
	/* GLib is linked in: no GIO modules of the host's GLib (other
	 * versions) may load; none is needed for a socket connection. The
	 * environment is set in main, before any thread. */
	const char *ans = g_getenv("VMCHAMP_GPUVIEW_ANSWER");
	D.answer_at_paint = ans && g_str_equal(ans, "paint");
	D.ctx = g_main_context_new();
	D.loop = g_main_loop_new(D.ctx, FALSE);
	D.thread = g_thread_new("dbus", run, NULL);
	return true;
}

static gboolean quit_loop(gpointer d)
{
	g_main_loop_quit(D.loop);
	return G_SOURCE_REMOVE;
}

static void op_stop(void)
{
	if (D.conn && !g_dbus_connection_is_closed(D.conn))
		g_dbus_connection_flush_sync(D.conn, NULL, NULL);
	if (D.thread) {
		g_main_context_invoke(D.ctx, quit_loop, NULL);
		g_thread_join(D.thread);
		D.thread = NULL;
	}
}

const SourceOps src_dbus = {
	.name = "dbus",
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
