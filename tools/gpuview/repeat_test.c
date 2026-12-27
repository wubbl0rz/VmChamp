// SPDX-License-Identifier: GPL-3.0-only
/* The unit test of repeat.h, built and run by gpuview_repeat_test.go. */
#include <stdio.h>

#include "repeat.h"

static int fails;
#define EXPECT(c) do { if (!(c)) { printf("line %d: %s\n", __LINE__, #c); fails++; } } while (0)

enum { K_E = 18, K_A = 30, K_SHIFT = 42, K_ACUTE = 13, K_INS = 110 };

int main(void)
{
	Repeat r = { 0 };
	EXPECT(!rp_repeats(&r, 0) && !rp_repeats(&r, K_A));
	rp_down(&r, K_A, 'a', false);
	EXPECT(rp_repeats(&r, K_A) && !rp_repeats(&r, K_E));
	/* a modifier pressed meanwhile keeps it, its own repeat does nothing */
	rp_down(&r, K_SHIFT, 0xffe1, false);
	EXPECT(rp_repeats(&r, K_A) && !rp_repeats(&r, K_SHIFT));
	rp_up(&r, K_SHIFT);
	EXPECT(rp_repeats(&r, K_A));
	/* the key pressed last; released in another order */
	rp_down(&r, K_E, 'e', false);
	EXPECT(rp_repeats(&r, K_E) && !rp_repeats(&r, K_A));
	rp_up(&r, K_A);
	EXPECT(rp_repeats(&r, K_E));
	rp_up(&r, K_E);
	EXPECT(!rp_repeats(&r, K_E) && !rp_repeats(&r, K_A));
	/* a dead key, a paste key, a key without a keysym: once, and the key
	 * held before stops */
	rp_down(&r, K_A, 'a', false);
	rp_down(&r, K_ACUTE, 0xfe51, false);
	EXPECT(!rp_repeats(&r, K_ACUTE) && !rp_repeats(&r, K_A));
	rp_down(&r, K_INS, 0xff63, true);
	EXPECT(!rp_repeats(&r, K_INS));
	rp_down(&r, K_INS, 0xff63, false);
	EXPECT(rp_repeats(&r, K_INS));
	rp_down(&r, K_A, 0, false);
	EXPECT(!rp_repeats(&r, K_A));
	/* AltGr, Caps and Num Lock */
	EXPECT(rp_modifier(0xfe03) && rp_modifier(0xffe5) && rp_modifier(0xff7f) && !rp_modifier(0xff08) && !rp_modifier(0xffff));
	if (fails)
		return 1;
	printf("ok\n");
	return 0;
}
