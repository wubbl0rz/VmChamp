// SPDX-License-Identifier: GPL-3.0-only
/* A hostile VNC server against libvncclient
 * (patches/libvncclient-upstream-fixes.patch): bounds_test trle|zrle|ultrazip
 * sends one rectangle that overruns a buffer without the patch. The
 * Dockerfile's gpuview stage builds libvncclient and this with
 * AddressSanitizer and runs each case. */
#include <rfb/rfbclient.h>
#include <stdio.h>
#include <string.h>
#include <sys/socket.h>
#include <unistd.h>
#include <zlib.h>

static unsigned char out[65536];
static size_t n;

static void put(const void *p, size_t len) { memcpy(out + n, p, len); n += len; }
static void fill(int c, size_t len) { memset(out + n, c, len); n += len; }
static void u8(int v) { fill(v, 1); }
static void u16(unsigned v) { u8(v >> 8 & 255); u8(v & 255); }
static void u32(uint32_t v) { u16(v >> 16); u16(v & 0xffff); }

/* a FramebufferUpdate of one rectangle, up to its data */
static void rect(int x, int y, int w, int h, uint32_t encoding)
{
	u8(0); u8(0); u16(1);
	u16(x); u16(y); u16(w); u16(h); u32(encoding);
}

int main(int argc, char **argv)
{
	const char *what = argc > 1 ? argv[1] : "";
	int sv[2];
	rfbClient *cl = rfbGetClient(8, 3, 4);

	cl->width = cl->height = 16;
	/* as src_vnc.c: 32 bits, x8r8g8b8 */
	cl->format.redShift = 16;
	cl->format.greenShift = 8;
	cl->format.blueShift = 0;
	if (!cl->MallocFrameBuffer(cl) || socketpair(AF_UNIX, SOCK_STREAM, 0, sv))
		return 1;
	cl->sock = sv[0];

	if (!strcmp(what, "trle")) {
		rect(0, 0, 16, 16, rfbEncodingTRLE);
		u8(128); /* plain RLE: 100 runs of one pixel, then an endless one */
		for (int i = 0; i < 100; i++)
			fill(0, 4);
		fill(0, 3);
		fill(0xff, 4000);
	} else if (!strcmp(what, "zrle")) {
		unsigned char raw[1 + 127 * 3 + 256], z[1024];
		z_stream zs = {.next_in = raw, .avail_in = sizeof(raw), .next_out = z, .avail_out = sizeof(z)};
		memset(raw, 130, sizeof(raw)); /* the indices: just past it */
		raw[0] = 127; /* a palette of 127 */
		/* a stream that goes on, as a server's does */
		if (deflateInit(&zs, 6) != Z_OK || deflate(&zs, Z_SYNC_FLUSH) != Z_OK)
			return 1;
		rect(0, 0, 16, 16, rfbEncodingZRLE);
		u32(zs.total_out);
		put(z, zs.total_out);
		deflateEnd(&zs);
	} else if (!strcmp(what, "ultrazip")) {
		static const unsigned char lzo[] = {21, 'a', 'a', 'a', 'a', 17, 0, 0};
		rect(1, 0, 64511, 1, rfbEncodingUltraZip);
		u32(sizeof(lzo));
		put(lzo, sizeof(lzo));
	} else {
		fprintf(stderr, "usage: bounds_test trle|zrle|ultrazip\n");
		return 2;
	}
	if (write(sv[1], out, n) != (ssize_t)n)
		return 1;
	close(sv[1]); /* whoever wants more gets the end, not a wait */
	rfbBool ok = HandleRFBServerMessage(cl);
	printf("bounds_test %s: survived (%s)\n", what, ok ? "taken" : "refused");
	return 0;
}
