// SPDX-License-Identifier: GPL-3.0-or-later
/*
 * vmchamp-gpuview: drawing without GL on Wayland (wlshm.c). The frame goes
 * into shared memory buffers (wl_shm) of our own sub-surface of SDL's
 * window, only the rows that changed, paced by the compositor's frame
 * callbacks. libwayland is the one SDL loaded (dlopen, no link).
 */
#ifndef WLSHM_H
#define WLSHM_H

#include <stdbool.h>

#include <SDL3/SDL.h>

#ifdef __linux__

/* Ready for win (SDL's Wayland window, not shown yet); false: not here,
 * why says it (the core draws with GL then). debug: each step on stderr. wake is pushed when the
 * compositor wants a frame or gives a buffer back. */
bool wls_init(SDL_Window *win, Uint32 wake, bool debug, const char **why);
/* The buffer to draw the next frame into, pw x ph pixels (XRGB8888), with
 * what the last frame showed; *fresh: nothing of it is (draw it whole).
 * NULL: not now (the compositor still has every buffer). */
SDL_Surface *wls_begin(int pw, int ph, bool *fresh);
/* Shows it, rects changed (buffer pixels); lw x lh the window's logical
 * size. n 0: nothing shown, the buffer stays for the next frame. */
void wls_end(const SDL_Rect *r, int n, int lw, int lh);
/* No frame shown and not yet on the screen: the next can come. */
bool wls_ready(void);
void wls_quit(void);
#else
/* macOS: no Wayland, wlshm.c is not built; the core draws with GL. */
static inline bool wls_init(SDL_Window *win, Uint32 wake, bool debug, const char **why)
{
	(void)win, (void)wake, (void)debug;
	*why = "no Wayland";
	return false;
}
static inline SDL_Surface *wls_begin(int pw, int ph, bool *fresh)
{
	(void)pw, (void)ph, (void)fresh;
	return NULL;
}
static inline void wls_end(const SDL_Rect *r, int n, int lw, int lh)
{
	(void)r, (void)n, (void)lw, (void)lh;
}
static inline bool wls_ready(void) { return true; }
static inline void wls_quit(void) {}
#endif

#endif
