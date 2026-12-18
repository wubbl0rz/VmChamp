// SPDX-License-Identifier: GPL-3.0-or-later
/* The unit test of cliptext.h, built and run by gpuview_cliptext_test.go.
 * No argument: the cases below, "ok" at the end. "check": reads texts
 * from stdin (each a 4-byte little-endian length and its bytes) and prints
 * for each "+ KEEP" (taken, KEEP bytes of it) or "-" (refused), for the
 * comparison with internal/bridge CheckText. */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "cliptext.h"

static int fails;

static void expect(const char *what, const char *s, size_t n, int ok, size_t keep)
{
	size_t k;
	char why[128] = "";
	bool got = cliptext_check(s, n, &k, why, sizeof(why));
	if (got != ok || (got && k != keep)) {
		printf("FAIL %s: got %s (%zu bytes kept; %s), want %s (%zu)\n", what, got ? "taken" : "refused", k, why,
			ok ? "taken" : "refused", keep);
		fails++;
	}
}

#define TAKEN(what, lit, keep) expect(what, lit, sizeof(lit) - 1, 1, keep)
#define REFUSED(what, lit) expect(what, lit, sizeof(lit) - 1, 0, 0)

static int check(void)
{
	static char buf[CLIPTEXT_MAX + 1];
	unsigned char h[4];
	while (fread(h, 1, 4, stdin) == 4) {
		size_t n = (size_t)h[0] | (size_t)h[1] << 8 | (size_t)h[2] << 16 | (size_t)h[3] << 24;
		if (n > sizeof(buf) || fread(buf, 1, n, stdin) != n)
			return 2;
		size_t k;
		char why[128];
		if (cliptext_check(buf, n, &k, why, sizeof(why)))
			printf("+ %zu\n", k);
		else
			printf("-\n");
	}
	return 0;
}

int main(int argc, char **argv)
{
	if (argc > 1 && !strcmp(argv[1], "check"))
		return check();

	/* taken */
	TAKEN("plain", "echo hello", 10);
	TAKEN("empty", "", 0);
	TAKEN("tabs and lines", "a\tb\nc\n\nd", 8);
	TAKEN("crlf", "one\r\ntwo\r\n", 8);
	TAKEN("line ends cut", "ls\n\r\n\n", 2);
	TAKEN("only line ends", "\r\n\n", 0);
	TAKEN("cr at the end", "ls\r", 2);
	TAKEN("umlauts", "Gr\xc3\xbc\xc3\x9f" "e \xc3\xa4\xc3\xb6\xc3\xbc", 14);
	TAKEN("emoji with zwj", "\xf0\x9f\x91\xa9\xe2\x80\x8d\xf0\x9f\x92\xbb", 11);
	TAKEN("emoji variation", "\xe2\x9d\xa4\xef\xb8\x8f", 6);
	TAKEN("accent after letter", "e\xcc\x81", 3);
	TAKEN("cjk", "\xe6\xbc\xa2\xe5\xad\x97", 6);
	TAKEN("latin-1 range letters", "\xc2\xa0\xc3\xbf", 4);

	/* control characters */
	REFUSED("esc", "a\x1b[201~rm -rf x");
	REFUSED("nul", "a\0b");
	REFUSED("bell", "\x07");
	REFUSED("del", "a\x7f");
	REFUSED("c1 csi", "a\xc2\x9b" "201~");
	REFUSED("c1 nel", "\xc2\x85");
	/* carriage returns */
	REFUSED("lone cr", "echo one\rrm -rf x");
	REFUSED("cr cr lf", "a\r\r\nb");
	/* invisible format characters */
	REFUSED("bidi override", "a\xe2\x80\xae" "b");
	REFUSED("bidi isolate", "\xe2\x81\xa6x");
	REFUSED("rlm", "\xe2\x80\x8f");
	REFUSED("zero width space", "r\xe2\x80\x8bm");
	REFUSED("word joiner", "\xe2\x81\xa0");
	REFUSED("invisible plus", "\xe2\x81\xa4");
	REFUSED("bom", "\xef\xbb\xbfls");
	REFUSED("arabic letter mark", "\xd8\x9c");
	REFUSED("soft hyphen", "a\xc2\xad" "b");
	REFUSED("line separator", "a\xe2\x80\xa8" "b");
	REFUSED("paragraph separator", "a\xe2\x80\xa9" "b");
	REFUSED("tag character", "\xf3\xa0\x80\x81");
	/* blank letters, lone marks */
	REFUSED("hangul filler", "ls\xe3\x85\xa4");
	REFUSED("braille blank", "\xe2\xa0\x80");
	REFUSED("mark at the start", "\xcc\x81" "a");
	REFUSED("mark at a line start", "a\n\xcc\xb6x");
	/* invalid UTF-8 */
	REFUSED("latin-1 byte", "Gr\xfc\xdf");
	REFUSED("cut short", "a\xe2\x82");
	REFUSED("overlong slash", "\xc0\xaf");
	REFUSED("overlong nul", "\xe0\x80\x80");
	REFUSED("surrogate", "\xed\xa0\x80");
	REFUSED("past 10ffff", "\xf4\x90\x80\x80");
	REFUSED("lone continuation", "\x80");

	/* the size */
	char *big = malloc(CLIPTEXT_MAX + 1);
	memset(big, 'a', CLIPTEXT_MAX + 1);
	expect("1 MiB", big, CLIPTEXT_MAX, 1, CLIPTEXT_MAX);
	expect("over 1 MiB", big, CLIPTEXT_MAX + 1, 0, 0);
	free(big);

	if (fails)
		return 1;
	printf("ok\n");
	return 0;
}
