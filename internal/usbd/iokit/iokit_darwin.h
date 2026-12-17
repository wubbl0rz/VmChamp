//go:build darwin && cgo

// The IO registry side of package iokit: plain C declarations for cgo.
#ifndef VMCHAMP_IOKIT_H
#define VMCHAMP_IOKIT_H

#include <stdint.h>
#include <IOKit/IOKitLib.h>

typedef struct {
	uint32_t location;
	uint8_t  address;
	uint16_t vendor, product;
	char     serial[128];
	int      deviceSpeed; // "Device Speed", -1 none
	int      usbSpeed;    // "USBSpeed", -1 none
	int      hub, input;
} vcDev;

// vcDevices lists every IOUSBHostDevice into a malloc'd array (*out, free
// it); the count, -1 on failure.
int vcDevices(vcDev **out);
// vcFill reads s into d; 0 ok.
int vcFill(io_service_t s, vcDev *d);
// vcWaitQuiet waits until s is done matching (its interfaces and HID
// devices are there), at most ms.
void vcWaitQuiet(io_service_t s, int ms);
// vcWatchStart reports each IOUSBHostDevice that shows up from now on to
// goVCArrived(handle, service); NULL and *ret on failure.
void *vcWatchStart(uintptr_t handle, int32_t *ret);
// vcWatchStop ends it: no goVCArrived runs once it returns.
void vcWatchStop(void *w);

#endif
