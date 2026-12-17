//go:build darwin && cgo

#ifndef VMCHAMP_LIBUSB_H
#define VMCHAMP_LIBUSB_H

#include <stdint.h>
#include <stdlib.h>
#include <libusb.h>

// vuTransfer is a transfer of buf (malloc'd, freed with the transfer) on ep
// of h, no timeout; its completion calls goUSBDone(handle).
struct libusb_transfer *vuTransfer(libusb_device_handle *h, uint8_t ep, uint8_t type,
	unsigned char *buf, int len, uintptr_t handle);
// vuHotplug calls goUSBLeft(handle, dev) when a vendor:product device leaves.
int vuHotplug(libusb_context *ctx, int vendor, int product, uintptr_t handle,
	libusb_hotplug_callback_handle *out);

#endif
