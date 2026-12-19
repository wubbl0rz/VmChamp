// SPDX-License-Identifier: GPL-3.0-or-later
/* The unit test of src_vnc.c's frame handling with a fake rfbClient and a
 * fake core (view_cmd, view_post, view_queued): a server's size beyond
 * MAX_DIM is refused before anything is allocated, and frame data beyond
 * QUEUE_MAX waits in the source (one rect) until the core has room. It
 * needs SDL3's and libvncclient's headers: the Dockerfile's gpuview stage
 * builds and runs it before vmchamp-gpuview. */
#include <stdlib.h>
#include <stdio.h>
#include <string.h>
static size_t callocs;
static void *count_calloc(size_t n, size_t s) { callocs++; return calloc(n, s); }
#define calloc(n, s) count_calloc(n, s)
#include "src_vnc.c"
#undef calloc
#ifndef QUEUE_MAX
#define QUEUE_MAX ((size_t)256 << 20)
#endif

SourceArgs source_args;
static size_t queued;
static int posted, last_kind, lx, ly, lw, lh;
static size_t last_len;
static char last_data[64];
static int hist[16][5];
Cmd *view_cmd(CmdKind k, size_t len) { Cmd *c = calloc(1, sizeof(Cmd) + len); c->kind = k; c->len = len; return c; }
void view_post(Cmd *c) { posted++; queued += c->len; last_kind = c->kind; last_len = c->len; memcpy(last_data, c->data, c->len < sizeof(last_data) ? c->len : sizeof(last_data)); lx = c->x; ly = c->y; lw = c->w; lh = c->h; if (posted <= 16) { int *e = hist[posted - 1]; e[0] = c->kind; e[1] = c->x; e[2] = c->y; e[3] = c->w; e[4] = c->h; } free(c); }
size_t view_queued(void) { return queued; }
static int fails;
#define EXPECT(c) do { if (!(c)) { printf("FAIL line %d: %s\n", __LINE__, #c); fails++; } } while (0)

int main(void)
{
	rfbClient cl;
	memset(&cl, 0, sizeof(cl));
	cl.width = 65535;
	cl.height = 65535;
	callocs = 0;
	rfbBool r = on_resize(&cl);
	EXPECT(r == FALSE);
	EXPECT(callocs == 0);
	EXPECT(cl.frameBuffer == NULL);
	EXPECT(posted == 0);
	free(cl.frameBuffer);
	cl.frameBuffer = NULL;
	cl.width = 0; cl.height = 480;
	EXPECT(on_resize(&cl) == FALSE);
	free(cl.frameBuffer);
	cl.frameBuffer = NULL;

	/* the queue bound */
	cl.width = 100; cl.height = 100;
	queued = 0; posted = 0;
	EXPECT(on_resize(&cl) == TRUE);
	EXPECT(posted == 1 && last_kind == C_SCANOUT_MEM);
	queued = 0;
	on_update(&cl, 0, 0, 10, 10);
	EXPECT(posted == 2 && last_kind == C_UPDATE_MEM);
	queued = QUEUE_MAX; /* the core is behind */
	for (int i = 0; i < 1000; i++)
		on_update(&cl, 10 + i % 50, 20, 5, 5 + i % 3);
	EXPECT(posted == 2);
	queued = 0; /* the core caught up: the next update sends what waits */
	on_update(&cl, 10, 20, 1, 1);
	/* the rect held back (all 1000 in one), then this one */
	EXPECT(posted == 4 && hist[2][0] == C_UPDATE_MEM && hist[2][1] == 10 && hist[2][2] == 20 && hist[2][3] == 54 && hist[2][4] == 7);
	EXPECT(hist[3][3] == 1 && hist[3][4] == 1);
	/* a resize while it is behind: the frame waits, updates melt into it */
	queued = QUEUE_MAX;
	cl.width = 200; cl.height = 100;
	EXPECT(on_resize(&cl) == TRUE);
	on_update(&cl, 0, 0, 200, 100);
	EXPECT(posted == 4);
	queued = 0;
	on_update(&cl, 5, 5, 1, 1);
	/* the whole frame of the new size, then the rect */
	EXPECT(posted == 6 && hist[4][0] == C_SCANOUT_MEM && hist[4][3] == 200 && hist[5][0] == C_UPDATE_MEM && hist[5][3] == 1);
	free(cl.frameBuffer);

	/* cut text: TigerVNC's trailing NUL goes, a NUL inside stays */
	posted = 0;
	on_cut_utf8(&cl, "hello\0", 6);
	EXPECT(posted == 1 && last_kind == C_CLIPBOARD && last_len == 5 && memcmp(last_data, "hello", 5) == 0);
	on_cut_utf8(&cl, "\0", 1);
	EXPECT(posted == 1);
	on_cut_utf8(&cl, "a\0b", 3);
	EXPECT(posted == 2 && last_len == 3);
	on_cut(&cl, "x\0", 2);
	EXPECT(posted == 3 && last_len == 1);
	if (fails)
		return 1;
	printf("ok\n");
	return 0;
}
