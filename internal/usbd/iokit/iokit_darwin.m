//go:build darwin && cgo

#import <Foundation/Foundation.h>
#include <IOKit/IOKitLib.h>
#include "iokit_darwin.h"
#include "_cgo_export.h"

static NSDictionary *props(io_registry_entry_t e) {
	CFMutableDictionaryRef p = NULL;
	if (IORegistryEntryCreateCFProperties(e, &p, kCFAllocatorDefault, 0) != KERN_SUCCESS || p == NULL)
		return nil;
	return CFBridgingRelease(p);
}

static NSNumber *num(NSDictionary *d, NSString *k) {
	id v = d[k];
	return [v isKindOfClass:[NSNumber class]] ? v : nil;
}

// A usage of the generic desktop page for a pointer, mouse, keyboard or keypad.
static int inputUsage(NSNumber *page, NSNumber *usage) {
	if (page.intValue != 1)
		return 0;
	switch (usage.intValue) {
	case 1: case 2: case 6: case 7:
		return 1;
	}
	return 0;
}

// hidInput: whether an IOHIDDevice is an input device; one that says
// nothing of its usages counts as one.
static int hidInput(NSDictionary *p) {
	if (p == nil)
		return 1;
	int seen = 0;
	id pairs = p[@"DeviceUsagePairs"];
	if ([pairs isKindOfClass:[NSArray class]]) {
		for (id it in pairs) {
			if (![it isKindOfClass:[NSDictionary class]])
				continue;
			NSNumber *pg = num(it, @"DeviceUsagePage"), *u = num(it, @"DeviceUsage");
			if (pg == nil || u == nil)
				continue;
			seen = 1;
			if (inputUsage(pg, u))
				return 1;
		}
	}
	NSNumber *pg = num(p, @"PrimaryUsagePage"), *u = num(p, @"PrimaryUsage");
	if (pg != nil && u != nil) {
		seen = 1;
		if (inputUsage(pg, u))
			return 1;
	}
	return !seen;
}

int vcFill(io_service_t s, vcDev *d) {
	@autoreleasepool {
		memset(d, 0, sizeof *d);
		NSDictionary *p = props(s);
		NSNumber *loc = num(p, @"locationID");
		if (p == nil || loc == nil)
			return -1;
		d->location = loc.unsignedIntValue;
		NSNumber *a = num(p, @"USB Address") ?: num(p, @"kUSBAddress");
		d->address = a.unsignedCharValue;
		d->vendor = num(p, @"idVendor").unsignedShortValue;
		d->product = num(p, @"idProduct").unsignedShortValue;
		id sn = p[@"USB Serial Number"] ?: p[@"kUSBSerialNumberString"];
		if ([sn isKindOfClass:[NSString class]])
			strlcpy(d->serial, [sn UTF8String], sizeof d->serial);
		NSNumber *sp = num(p, @"Device Speed");
		d->deviceSpeed = sp ? sp.intValue : -1;
		sp = num(p, @"USBSpeed");
		d->usbSpeed = sp ? sp.intValue : -1;
		NSNumber *cls = num(p, @"bDeviceClass");
		d->hub = cls != nil && cls.intValue == 9;

		// Input: any interface with the boot keyboard or mouse protocol, any
		// HID device with a keyboard or pointer usage. Unsure is input.
		int ifaces = 0, input = 0;
		io_iterator_t it;
		if (IORegistryEntryCreateIterator(s, kIOServicePlane, kIORegistryIterateRecursively, &it) == KERN_SUCCESS) {
			io_registry_entry_t e;
			while ((e = IOIteratorNext(it))) {
				if (IOObjectConformsTo(e, "IOUSBHostInterface")) {
					ifaces++;
					NSDictionary *q = props(e);
					NSNumber *c = num(q, @"bInterfaceClass"), *pr = num(q, @"bInterfaceProtocol");
					if (c == nil || (c.intValue == 3 && (pr == nil || pr.intValue == 1 || pr.intValue == 2)))
						input = 1;
				} else if (IOObjectConformsTo(e, "IOHIDDevice")) {
					if (hidInput(props(e)))
						input = 1;
				}
				IOObjectRelease(e);
			}
			IOObjectRelease(it);
		} else {
			input = 1;
		}
		// No interfaces to look at (not configured, or captured): unsure.
		if (ifaces == 0 && !d->hub)
			input = 1;
		d->input = input;
		return 0;
	}
}

int vcDevices(vcDev **out) {
	io_iterator_t it;
	*out = NULL;
	if (IOServiceGetMatchingServices(MACH_PORT_NULL, IOServiceMatching("IOUSBHostDevice"), &it) != KERN_SUCCESS)
		return -1;
	int n = 0, cap = 16;
	vcDev *a = malloc(cap * sizeof *a);
	io_service_t s;
	while ((s = IOIteratorNext(it))) {
		if (n == cap) {
			cap *= 2;
			a = realloc(a, cap * sizeof *a);
		}
		if (vcFill(s, &a[n]) == 0)
			n++;
		IOObjectRelease(s);
	}
	IOObjectRelease(it);
	*out = a;
	return n;
}

void vcWaitQuiet(io_service_t s, int ms) {
	mach_timespec_t t = {ms / 1000, (ms % 1000) * 1000000};
	IOServiceWaitQuiet(s, &t);
}

@interface VCWatch : NSObject {
@public
	IONotificationPortRef port;
	io_iterator_t iter;
	dispatch_queue_t q;
}
@end
@implementation VCWatch
@end

// arrived hands each new service to Go, which releases it.
static void arrived(void *refcon, io_iterator_t it) {
	io_service_t s;
	while ((s = IOIteratorNext(it)))
		goVCArrived((uintptr_t)refcon, s);
}

void *vcWatchStart(uintptr_t handle, int32_t *ret) {
	VCWatch *w = [VCWatch new];
	w->q = dispatch_queue_create("vmchamp.usbd.watch", DISPATCH_QUEUE_SERIAL);
	w->port = IONotificationPortCreate(MACH_PORT_NULL);
	if (w->port == NULL) {
		*ret = kIOReturnNoResources;
		return NULL;
	}
	IONotificationPortSetDispatchQueue(w->port, w->q);
	__block kern_return_t kr;
	dispatch_sync(w->q, ^{
		kr = IOServiceAddMatchingNotification(w->port, kIOFirstMatchNotification,
			IOServiceMatching("IOUSBHostDevice"), arrived, (void *)handle, &w->iter);
		if (kr == KERN_SUCCESS) {
			// The devices there already are no arrivals; draining arms it.
			io_service_t s;
			while ((s = IOIteratorNext(w->iter)))
				IOObjectRelease(s);
		}
	});
	if (kr != KERN_SUCCESS) {
		IONotificationPortDestroy(w->port);
		*ret = kr;
		return NULL;
	}
	return (__bridge_retained void *)w;
}

void vcWatchStop(void *p) {
	VCWatch *w = (__bridge_transfer VCWatch *)p;
	dispatch_sync(w->q, ^{
		IOObjectRelease(w->iter);
		IONotificationPortDestroy(w->port);
	});
}
