package main

import "testing"

// Codex's error says the login was ended only where a 401 is said as an
// HTTP status, or in its words for a refresh that only a new login mends.
// A 401 anywhere else (a duration, an offset, a port, another request) and
// "sign in again" without the refresh are no answer: the host then keeps
// the login in the machines.
func TestCodexEndedSaid(t *testing.T) {
	for _, s := range []string{
		// Seen live with Codex 0.174.0.
		"failed to fetch codex rate limits: GET https://chatgpt.com/backend-api/wham/usage failed: 401 Unauthorized",
		"workspace routing discovery unauthorized (401)",
		"Your access token could not be refreshed because your refresh token was revoked. Please log out and sign in again.",
		// Its other refresh failures, and the status as it may be written.
		"Your refresh token has expired. Please sign in again.",
		"Your access token could not be refreshed because your refresh token was already used. Please log out and sign in again.",
		"Your access token could not be refreshed. Please log out and sign in again.",
		"401 Unauthorized", "request failed: 401 unauthorized.", "unexpected status 401", "status: 401", "status code 401: no bearer",
		"HTTP 401", "http 401.", "HTTP/1.1 401 Unauthorized", "status=401, body empty", "error (401)",
	} {
		if !codexEndedSaid(s) {
			t.Errorf("%q does not say the login ended", s)
		}
	}
	for _, s := range []string{
		"request timed out after 401 ms", "retry in 401 seconds", "at byte 401:", "proxy 10.0.0.1:401", "429 (request 401)",
		"please sign in again later, service is down (503)", "sign in again",
		"401", "error 401.", "401 requests left", "status 4011", "status 401.7", "status 401x", "nostatus 401",
		"xhttp 401", "(4010)", "request req_8401f2 failed: 503 Service Unavailable", "request 14013 failed, try again",
		"failed after 2401 ms (trace x401-77a)", "v1.401.2", "500 Internal Server Error", "",
	} {
		if codexEndedSaid(s) {
			t.Errorf("%q says the login ended", s)
		}
	}
}
