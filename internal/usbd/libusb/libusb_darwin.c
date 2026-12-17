//go:build darwin && cgo && usbd

#include "libusb_darwin.h"
#include "_cgo_export.h"

static void LIBUSB_CALL done(struct libusb_transfer *t) {
	goUSBDone((uintptr_t)t->user_data);
}

struct libusb_transfer *vuTransfer(libusb_device_handle *h, uint8_t ep, uint8_t type,
	unsigned char *buf, int len, uintptr_t handle) {
	struct libusb_transfer *t = libusb_alloc_transfer(0);
	if (t == NULL)
		return NULL;
	t->dev_handle = h;
	t->endpoint = ep;
	t->type = type;
	t->timeout = 0;
	t->buffer = buf;
	t->length = len;
	t->user_data = (void *)handle;
	t->callback = done;
	t->flags = LIBUSB_TRANSFER_FREE_BUFFER;
	return t;
}

static int LIBUSB_CALL left(libusb_context *ctx, libusb_device *dev, libusb_hotplug_event ev, void *user) {
	(void)ctx;
	(void)ev;
	goUSBLeft((uintptr_t)user, dev);
	return 0;
}

int vuHotplug(libusb_context *ctx, int vendor, int product, uintptr_t handle,
	libusb_hotplug_callback_handle *out) {
	return libusb_hotplug_register_callback(ctx, LIBUSB_HOTPLUG_EVENT_DEVICE_LEFT, 0,
		vendor, product, LIBUSB_HOTPLUG_MATCH_ANY, left, (void *)handle, out);
}
