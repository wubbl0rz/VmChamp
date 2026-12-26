// SPDX-License-Identifier: GPL-3.0-or-later
/*
 * vmchamp-gpuview on macOS: the Cmd keys in the machine. Cmd goes to the
 * guest only with another key, never alone (a tap of Cmd, as in Cmd+Tab,
 * would open IceWM's menu as Super):
 *
 *   Cmd+C  Ctrl+Insert   copy  } the CUA keys: copy, paste and cut in
 *   Cmd+V  Shift+Insert  paste } GTK, Qt, browsers and xterm alike; Ctrl+C
 *   Cmd+X  Shift+Delete  cut   } would stop the program in a terminal
 *   Cmd+A  Ctrl+A
 *   Cmd+Z  Ctrl+Z (Cmd+Shift+Z: Ctrl+Shift+Z)
 *   Cmd+Q, Cmd+H, Cmd+W: nothing (the viewer's menu has no keys for them;
 *          the window closes with its button)
 *   Cmd+other key: Super+key
 *
 * The letters are the host layout's (SDL's key code), so Cmd+Z is Z on a
 * German keyboard too; what is sent is by position (evdev), which the
 * guest reads with the host's layout. Pure C without SDL: the unit test
 * (cmdkeys_test.go) builds it on Linux.
 */
#ifndef CMDKEYS_H
#define CMDKEYS_H

#include <stdbool.h>
#include <stdint.h>
#include <string.h>

/* Linux evdev codes */
enum {
	CK_LEFTCTRL = 29,
	CK_RIGHTSHIFT = 54,
	CK_RIGHTCTRL = 97,
	CK_INSERT = 110,
	CK_DELETE = 111,
	CK_LEFTMETA = 125,
	CK_RIGHTMETA = 126,
};

/* X11 keysyms of what is sent instead */
#define CK_SYM_INSERT 0xff63u
#define CK_SYM_DELETE 0xffffu
#define CK_SYM_CTRL_R 0xffe4u
#define CK_SYM_SHIFT_R 0xffe2u
#define CK_SYM_SUPER_L 0xffebu

/* the modifiers Cmd stands for in the guest */
enum { CK_V_CTRL = 1, CK_V_SHIFT = 2, CK_V_SUPER = 4 };

typedef struct {
	unsigned evdev;
	uint32_t keysym;
	bool down;
} CkOut;

#define CK_OUT_MAX 8
#define CK_KEYS 256

typedef struct {
	bool cmd;      /* a Cmd key is held (not sent itself) */
	uint8_t vmods; /* CK_V_*: down in the guest for Cmd */
	struct {
		bool set;
		unsigned out; /* the key its press sent; 0: nothing */
		uint32_t sym;
	} held[CK_KEYS];
} CmdKeys;

/* Whether mods (SDL_Keymod) has a key of mask down, either side, and no
 * other modifier: mask has the bits of the left and the right key, a person
 * presses one. */
static inline bool ck_only(unsigned mods, unsigned mask)
{
	return (mods & mask) && !(mods & ~mask);
}

/* The X11 keysym of a dead key by the accent it gives with a space, 0:
 * none. */
static inline uint32_t ck_dead(uint32_t ch)
{
	switch (ch) {
	case '`': return 0xfe50;
	case 0xb4: return 0xfe51;
	case '^':
	case 0x2c6: return 0xfe52;
	case '~':
	case 0x2dc: return 0xfe53;
	case 0xaf: return 0xfe54;
	case 0x2d8: return 0xfe55;
	case 0x2d9: return 0xfe56;
	case 0xa8: return 0xfe57;
	case 0xb0:
	case 0x2da: return 0xfe58;
	case 0x2dd: return 0xfe59;
	case 0x2c7: return 0xfe5a;
	case 0xb8: return 0xfe5b;
	case 0x2db: return 0xfe5c;
	}
	return 0;
}

static inline int ck_vmods(CmdKeys *s, uint8_t want, CkOut *o)
{
	static const struct {
		uint8_t bit;
		unsigned evdev;
		uint32_t sym;
	} m[] = { { CK_V_CTRL, CK_RIGHTCTRL, CK_SYM_CTRL_R }, { CK_V_SHIFT, CK_RIGHTSHIFT, CK_SYM_SHIFT_R },
		{ CK_V_SUPER, CK_LEFTMETA, CK_SYM_SUPER_L } };
	int n = 0;
	for (int i = 0; i < 3; i++)
		if ((s->vmods & m[i].bit) && !(want & m[i].bit))
			o[n++] = (CkOut){ m[i].evdev, m[i].sym, false };
	for (int i = 0; i < 3; i++)
		if (!(s->vmods & m[i].bit) && (want & m[i].bit))
			o[n++] = (CkOut){ m[i].evdev, m[i].sym, true };
	s->vmods = want;
	return n;
}

/* The guest's keys for a key event of the host: evdev and keysym of the
 * key, letter the host layout's lower-case letter of it (0: none). Fills
 * o (CK_OUT_MAX) and returns how many. */
static inline int cmdkeys_map(CmdKeys *s, unsigned evdev, uint32_t keysym, char letter, bool down, CkOut *o)
{
	if (evdev == CK_LEFTMETA || evdev == CK_RIGHTMETA) {
		if (down) {
			s->cmd = true;
			return 0;
		}
		s->cmd = false;
		return ck_vmods(s, 0, o);
	}
	if (evdev >= CK_KEYS) {
		o[0] = (CkOut){ evdev, keysym, down };
		return 1;
	}
	if (!down) {
		if (!s->held[evdev].set) {
			o[0] = (CkOut){ evdev, keysym, false };
			return 1;
		}
		unsigned out = s->held[evdev].out;
		uint32_t sym = s->held[evdev].sym;
		s->held[evdev].set = false;
		if (!out)
			return 0;
		o[0] = (CkOut){ out, sym, false };
		return 1;
	}
	unsigned out = evdev;
	uint32_t sym = keysym;
	uint8_t want;
	if (!s->cmd) {
		s->held[evdev].set = true;
		s->held[evdev].out = evdev;
		s->held[evdev].sym = keysym;
		o[0] = (CkOut){ evdev, keysym, true };
		return 1;
	}
	switch (letter) {
	case 'c':
		want = CK_V_CTRL;
		out = CK_INSERT;
		sym = CK_SYM_INSERT;
		break;
	case 'v':
		want = CK_V_SHIFT;
		out = CK_INSERT;
		sym = CK_SYM_INSERT;
		break;
	case 'x':
		want = CK_V_SHIFT;
		out = CK_DELETE;
		sym = CK_SYM_DELETE;
		break;
	case 'a':
	case 'z': want = CK_V_CTRL; break;
	case 'q':
	case 'h':
	case 'w':
		s->held[evdev].set = true;
		s->held[evdev].out = 0;
		return 0;
	default: want = CK_V_SUPER; break;
	}
	int n = ck_vmods(s, want, o);
	s->held[evdev].set = true;
	s->held[evdev].out = out;
	s->held[evdev].sym = sym;
	o[n++] = (CkOut){ out, sym, true };
	return n;
}

/* After the focus is gone (the viewer released all keys in the guest). */
static inline void cmdkeys_reset(CmdKeys *s)
{
	memset(s, 0, sizeof(*s));
}

#endif
