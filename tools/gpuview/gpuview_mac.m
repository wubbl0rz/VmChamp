// SPDX-License-Identifier: GPL-3.0-or-later
/*
 * vmchamp-gpuview on macOS: SDL's menu without the keys of Quit, Hide,
 * Hide Others and Close (Cmd+Q, Cmd+H, Cmd+Alt+H, Cmd+W), so none of them
 * quits, hides or closes the viewer by accident while one works in the
 * machine (cmdkeys.h: they do nothing there either). The menu items stay,
 * the window closes with its button. Minimize (Cmd+M) and full screen
 * (Ctrl+Cmd+F) keep their keys.
 */
#import <Cocoa/Cocoa.h>
#import <Carbon/Carbon.h>

static void strip(NSMenu *m)
{
	for (NSMenuItem *it in [m itemArray]) {
		SEL a = [it action];
		if (a == @selector(terminate:) || a == @selector(hide:) || a == @selector(hideOtherApplications:) ||
			a == @selector(performClose:))
			[it setKeyEquivalent:@""];
		if ([it hasSubmenu])
			strip([it submenu]);
	}
}

/* The character of a key (raw: SDL's raw code) in the Mac's layout with
 * these modifiers, 0: none. dead: it is a dead key, the character is its
 * accent. SDL swaps the codes 10 and 50 of an ISO keyboard: back. */
uint32_t mac_char(int raw, bool shift, bool caps, bool option, bool *dead)
{
	*dead = false;
	UInt32 type = LMGetKbdType();
	if ((raw == 10 || raw == 50) && KBGetLayoutType(type) == kKeyboardISO)
		raw = 60 - raw;
	TISInputSourceRef in = TISCopyCurrentKeyboardLayoutInputSource();
	CFDataRef d = in ? TISGetInputSourceProperty(in, kTISPropertyUnicodeKeyLayoutData) : NULL;
	uint32_t ch = 0;
	if (d && raw >= 0 && raw < 128) {
		const UCKeyboardLayout *l = (const UCKeyboardLayout *)CFDataGetBytePtr(d);
		UInt32 mods = ((shift ? shiftKey : 0) | (caps ? alphaLock : 0) | (option ? optionKey : 0)) >> 8;
		UInt32 state = 0;
		UniChar s[8];
		UniCharCount n = 0;
		OSStatus e = UCKeyTranslate(l, (UInt16)raw, kUCKeyActionDown, mods, type, 0, &state, 8, &n, s);
		if (!e && !n && state) {
			*dead = true;
			e = UCKeyTranslate(l, kVK_Space, kUCKeyActionDown, 0, type, 0, &state, 8, &n, s);
		}
		if (!e && n == 1 && s[0] >= 0x20 && s[0] != 0x7f)
			ch = s[0];
	}
	if (in)
		CFRelease(in);
	return ch;
}

void mac_menu_keys(void)
{
	if (NSApp && [NSApp mainMenu])
		strip([NSApp mainMenu]);
}
