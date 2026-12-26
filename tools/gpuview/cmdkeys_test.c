// SPDX-License-Identifier: GPL-3.0-or-later
/* The unit test of cmdkeys.h, built and run by cmdkeys_test.go. */
#include <stdio.h>
#include <stdlib.h>

#include "cmdkeys.h"

static CmdKeys S;
static int fails;

/* evdev codes of letters (US positions) */
enum { K_Q = 16, K_W = 17, K_Y = 21, K_A = 30, K_H = 35, K_Z = 44, K_X = 45, K_C = 46, K_V = 47, K_F = 33, K_LSHIFT = 42 };

static void expect(const char *what, unsigned evdev, char letter, int down, const char *want)
{
	CkOut o[CK_OUT_MAX];
	int n = cmdkeys_map(&S, evdev, 0, letter, down, o);
	char got[256] = "";
	for (int i = 0; i < n; i++) {
		char b[32];
		snprintf(b, sizeof(b), "%s%u%c", i ? " " : "", o[i].evdev, o[i].down ? '+' : '-');
		strcat(got, b);
	}
	if (strcmp(got, want)) {
		printf("FAIL %s: got \"%s\", want \"%s\"\n", what, got, want);
		fails++;
	}
}

int main(void)
{
	/* without Cmd: as it is */
	expect("c down", K_C, 'c', 1, "46+");
	expect("c up", K_C, 'c', 0, "46-");

	/* Cmd alone: nothing */
	expect("cmd down", CK_LEFTMETA, 0, 1, "");
	expect("cmd up", CK_LEFTMETA, 0, 0, "");

	/* Cmd+C: Ctrl+Insert */
	expect("cmd", CK_LEFTMETA, 0, 1, "");
	expect("cmd+c", K_C, 'c', 1, "97+ 110+");
	expect("c up", K_C, 'c', 0, "110-");
	/* then Cmd+V: Shift+Insert, Ctrl let go first */
	expect("cmd+v", K_V, 'v', 1, "97- 54+ 110+");
	expect("v up", K_V, 'v', 0, "110-");
	expect("cmd up", CK_LEFTMETA, 0, 0, "54-");

	/* Cmd+X: Shift+Delete; Cmd let go before X */
	expect("cmd", CK_RIGHTMETA, 0, 1, "");
	expect("cmd+x", K_X, 'x', 1, "54+ 111+");
	expect("cmd up", CK_RIGHTMETA, 0, 0, "54-");
	expect("x up", K_X, 'x', 0, "111-");

	/* Cmd+A, Cmd+Z: Ctrl; on a German keyboard Z is at Y's place */
	expect("cmd", CK_LEFTMETA, 0, 1, "");
	expect("cmd+a", K_A, 'a', 1, "97+ 30+");
	expect("a up", K_A, 'a', 0, "30-");
	expect("cmd+z (de)", K_Y, 'z', 1, "21+");
	expect("z up", K_Y, 'z', 0, "21-");
	expect("cmd up", CK_LEFTMETA, 0, 0, "97-");

	/* Cmd+Shift+Z: Ctrl+Shift+Z (Shift as it is) */
	expect("shift", K_LSHIFT, 0, 1, "42+");
	expect("cmd", CK_LEFTMETA, 0, 1, "");
	expect("cmd+shift+z", K_Z, 'z', 1, "97+ 44+");
	expect("z up", K_Z, 'z', 0, "44-");
	expect("cmd up", CK_LEFTMETA, 0, 0, "97-");
	expect("shift up", K_LSHIFT, 0, 0, "42-");

	/* Cmd+Q, Cmd+H, Cmd+W: nothing, down and up */
	expect("cmd", CK_LEFTMETA, 0, 1, "");
	expect("cmd+q", K_Q, 'q', 1, "");
	expect("q up", K_Q, 'q', 0, "");
	expect("cmd+h", K_H, 'h', 1, "");
	expect("h up", K_H, 'h', 0, "");
	expect("cmd+w", K_W, 'w', 1, "");
	expect("w up", K_W, 'w', 0, "");
	/* another key: Super+key */
	expect("cmd+f", K_F, 'f', 1, "125+ 33+");
	expect("f up", K_F, 'f', 0, "33-");
	expect("cmd up", CK_LEFTMETA, 0, 0, "125-");

	/* reset after the focus went */
	expect("cmd", CK_LEFTMETA, 0, 1, "");
	cmdkeys_reset(&S);
	expect("c after reset", K_C, 'c', 1, "46+");
	expect("c up", K_C, 'c', 0, "46-");

	/* a paste key with one Cmd key, left (0x400) or right (0x800), as a
	 * person presses it; not with another modifier (Shift 0x1) */
	if (!ck_only(0x400, 0xc00) || !ck_only(0x800, 0xc00) || !ck_only(0xc00, 0xc00) || ck_only(0x401, 0xc00) ||
		ck_only(0, 0xc00)) {
		printf("ck_only\n");
		fails++;
	}
	if (ck_dead('~') != 0xfe53 || ck_dead('^') != 0xfe52 || ck_dead(0xb4) != 0xfe51 || ck_dead('n')) {
		printf("ck_dead\n");
		fails++;
	}

	if (fails)
		return 1;
	printf("ok\n");
	return 0;
}
