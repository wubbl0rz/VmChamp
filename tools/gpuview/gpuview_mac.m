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

void mac_menu_keys(void)
{
	if (NSApp && [NSApp mainMenu])
		strip([NSApp mainMenu]);
}
