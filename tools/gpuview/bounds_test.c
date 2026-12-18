// SPDX-License-Identifier: GPL-3.0-or-later
/* The unit test of bounds.h, built and run by gpuview_bounds_test.go. */
#include <limits.h>
#include <stdio.h>

#include "bounds.h"

static int fails;

#define EXPECT(cond, want)                                                   \
	do {                                                                     \
		if ((cond) != (want)) {                                              \
			printf("FAIL %s: want %s\n", #cond, (want) ? "true" : "false"); \
			fails++;                                                         \
		}                                                                    \
	} while (0)

int main(void)
{
	/* rect_in: in, at the edges, out, and sums that overflow in int */
	EXPECT(rect_in(0, 0, 640, 480, 640, 480), true);
	EXPECT(rect_in(639, 479, 1, 1, 640, 480), true);
	EXPECT(rect_in(640, 480, 0, 0, 640, 480), true);
	EXPECT(rect_in(10, 10, 0, 0, 640, 480), true);
	EXPECT(rect_in(639, 0, 2, 1, 640, 480), false);
	EXPECT(rect_in(0, 479, 1, 2, 640, 480), false);
	EXPECT(rect_in(641, 0, 0, 1, 640, 480), false);
	EXPECT(rect_in(-1, 0, 1, 1, 640, 480), false);
	EXPECT(rect_in(0, -1, 1, 1, 640, 480), false);
	EXPECT(rect_in(0, 0, -1, 1, 640, 480), false);
	EXPECT(rect_in(INT_MAX - 100, 0, 200, 1, 640, 480), false);
	EXPECT(rect_in(0, INT_MAX - 100, 1, 200, 640, 480), false);
	EXPECT(rect_in(INT_MAX, INT_MAX, INT_MAX, INT_MAX, 640, 480), false);
	/* the DMABUF2 case: unsigned x + w that wraps in 32 bits */
	EXPECT(rect_in(UINT32_MAX, 0, 1, 1, MAX_DIM, MAX_DIM), false);
	EXPECT(rect_in(1, 0, UINT32_MAX, 1, MAX_DIM, MAX_DIM), false);
	EXPECT(rect_in(0, 0, MAX_DIM, MAX_DIM, MAX_DIM, MAX_DIM), true);

	/* dim_ok: what on_resize takes before it allocates */
	EXPECT(dim_ok(1, 1), true);
	EXPECT(dim_ok(MAX_DIM, MAX_DIM), true);
	EXPECT(dim_ok(0, 480), false);
	EXPECT(dim_ok(640, 0), false);
	EXPECT(dim_ok(MAX_DIM + 1, 1), false);
	EXPECT(dim_ok(65535, 65535), false);
	EXPECT(dim_ok(-1, 480), false);

	/* clamp_dim */
	EXPECT(clamp_dim(-5) == 0, true);
	EXPECT(clamp_dim(INT_MIN) == 0, true);
	EXPECT(clamp_dim(INT_MAX) == MAX_DIM, true);
	EXPECT(clamp_dim(100) == 100, true);

	/* queue_room: one command always, else at most QUEUE_MAX */
	EXPECT(queue_room(0, (size_t)MAX_DIM * MAX_DIM * 4), true);
	EXPECT(queue_room(1, (size_t)MAX_DIM * MAX_DIM * 4), false);
	EXPECT(queue_room(QUEUE_MAX - 100, 100), true);
	EXPECT(queue_room(QUEUE_MAX - 100, 101), false);
	EXPECT(queue_room(QUEUE_MAX + 1, 1), false);
	EXPECT(queue_room(SIZE_MAX, SIZE_MAX), false);

	/* map_fits: a short memfd is refused, a dmabuf without a size taken */
	EXPECT(map_fits(true, 4096, 4096), true);
	EXPECT(map_fits(true, 4096, 4097), false);
	EXPECT(map_fits(true, 0, 1), false);
	EXPECT(map_fits(false, 0, 1 << 20), true);
	EXPECT(map_fits(false, 8192, 8193), false);
	EXPECT(map_fits(false, 8192, 8192), true);

	if (fails)
		return 1;
	printf("ok\n");
	return 0;
}
