// SPDX-License-Identifier: GPL-3.0-only
/* The unit test of hostkeys.c, built and run by gpuview_hostkeys_linux_test.go.
 *
 *   hostkeys_test wayland           keymaps made by libxkbcommon
 *   hostkeys_test x11 LAYOUT[:VARIANT]   the layout of the server at $DISPLAY
 *
 * Prints ok, or what is wrong; exit 77: a library is missing. */
#include <dlfcn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "hostkeys.h"

enum { K_1 = 2, K_2 = 3, K_4 = 5, K_6 = 7, K_E = 18, K_LBR = 26, K_RBR = 27, K_SEMI = 39, K_QUOTE = 40, K_GRAVE = 41, K_EQUAL = 13 };

static const struct {
	const char *layout;
	unsigned evdev, mods;
	uint32_t want;
} T[] = {
	{ "de", K_EQUAL, 0, 0xfe51 },                   /* ´ dead_acute */
	{ "de", K_EQUAL, HK_SHIFT, 0xfe50 },            /* ` dead_grave */
	{ "de", K_GRAVE, 0, 0xfe52 },                   /* ^ dead_circumflex */
	{ "de", K_EQUAL, HK_CAPS, 0xfe51 },
	{ "de", K_E, 0, 0 },
	{ "de", K_E, HK_LEVEL3, 0 },                    /* the euro sign */
	{ "de", K_LBR, HK_LEVEL3, 0xfe57 },             /* AltGr+ü dead_diaeresis */
	{ "fr", K_LBR, 0, 0xfe52 },
	{ "fr", K_LBR, HK_SHIFT, 0xfe57 },
	{ "es", K_LBR, 0, 0xfe50 },
	{ "es", K_LBR, HK_SHIFT, 0xfe52 },
	{ "es", K_QUOTE, 0, 0xfe51 },
	{ "es", K_QUOTE, HK_SHIFT, 0xfe57 },
	{ "es", K_SEMI, HK_LEVEL3, 0xfe53 },            /* AltGr+ñ dead_tilde */
	{ "us", K_QUOTE, 0, 0 },
	{ "us", K_GRAVE, HK_SHIFT, 0 },
	{ "us:intl", K_QUOTE, 0, 0xfe51 },
	{ "us:intl", K_QUOTE, HK_SHIFT, 0xfe57 },
	{ "us:intl", K_GRAVE, 0, 0xfe50 },
	{ "us:intl", K_GRAVE, HK_SHIFT, 0xfe53 },
	{ "us:intl", K_6, HK_SHIFT, 0xfe52 },
	{ "us:intl", K_6, 0, 0 },
};
#define N (sizeof(T) / sizeof(T[0]))

static int fails;

static void check(size_t i, uint32_t got)
{
	if (got == T[i].want)
		return;
	printf("%s: key %u mods %u: %#x, want %#x\n", T[i].layout, T[i].evdev, T[i].mods, got, T[i].want);
	fails++;
}

struct names {
	const char *rules, *model, *layout, *variant, *options;
};

static int wayland(void)
{
	void *h = dlopen("libxkbcommon.so.0", RTLD_NOW);
	if (!h)
		return 77;
	void *(*ctx_new)(int) = dlsym(h, "xkb_context_new");
	void *(*from_names)(void *, const struct names *, int) = dlsym(h, "xkb_keymap_new_from_names");
	char *(*text)(void *, int) = dlsym(h, "xkb_keymap_get_as_string");
	void *ctx = ctx_new(0);
	if (hk_dead_wayland(K_EQUAL, 0)) {
		printf("a dead key without a keymap\n");
		fails++;
	}
	for (size_t i = 0; i < N; i++) {
		char lay[32];
		snprintf(lay, sizeof(lay), "%s", T[i].layout);
		char *v = strchr(lay, ':');
		if (v)
			*v++ = 0;
		struct names n = { "evdev", "pc105", lay, v ? v : "", "" };
		void *km = from_names(ctx, &n, 0);
		if (!km)
			return 77; /* no xkb-data */
		if (!hk_keymap(text(km, 1))) {
			printf("%s: the keymap is refused\n", T[i].layout);
			return 1;
		}
		check(i, hk_dead_wayland(T[i].evdev, T[i].mods));
	}
	/* two layouts, the second in use */
	struct names n = { "evdev", "pc105", "us,de", "", "" };
	hk_keymap(text(from_names(ctx, &n, 0), 1));
	uint32_t first = hk_dead_wayland(K_EQUAL, 0);
	hk_group(1);
	if (first || hk_dead_wayland(K_EQUAL, 0) != 0xfe51) {
		printf("us,de: the layout in use is not looked at\n");
		fails++;
	}
	if (hk_keymap("not a keymap") || hk_dead_wayland(K_EQUAL, 0)) {
		printf("a broken keymap is taken\n");
		fails++;
	}
	hk_wayland_quit();
	return 0;
}

static int x11(const char *layout)
{
	void *h = dlopen("libX11.so.6", RTLD_NOW);
	if (!h)
		return 77;
	void *(*open_display)(const char *) = dlsym(h, "XOpenDisplay");
	void *dpy = open_display(NULL);
	if (!dpy) {
		printf("no X server\n");
		return 1;
	}
	int n = 0;
	for (size_t i = 0; i < N; i++)
		if (!strcmp(T[i].layout, layout)) {
			check(i, hk_dead_x11(dpy, T[i].evdev + 8, T[i].mods));
			n++;
		}
	if (!n) {
		printf("no cases for %s\n", layout);
		return 1;
	}
	return 0;
}

int main(int argc, char **argv)
{
	/* AccessX_Enable, Shift_L, e, ISO_Level3_Shift are no dead keys */
	if (hk_dead_sym(0xfe70) || hk_dead_sym(0xffe1) || hk_dead_sym('e') || hk_dead_sym(0xfe03) ||
		hk_dead_sym(0xfe50) != 0xfe50 || hk_dead_sym(0xfe8c) != 0xfe8c) {
		printf("hk_dead_sym\n");
		fails++;
	}
	int r = argc > 2 && !strcmp(argv[1], "x11") ? x11(argv[2]) : wayland();
	if (r || fails)
		return r ? r : 1;
	printf("ok\n");
	return 0;
}
