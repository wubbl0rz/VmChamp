package main

import (
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// FuzzTestQuery: filter test's target (also what a machine asks with
// vmchamp-info test, through the bridge) reads or fails, never panics;
// one that reads has a port 1-65535, an IPv4 address or a name of
// [a-z0-9.-_] with a dot, never both, and udp carries no name.
func FuzzTestQuery(f *testing.F) {
	for _, s := range []string{
		"https://github.com", "http://Example.COM:8080/x", "pypi.org", "pypi.org:22", "1.2.3.4:53", "host:5432",
		"[::1]:80", "https://user@evil.com@good.com/", "ftp://x.y", "a.b:0", "a.b:99999", "a.b:+80", "a b.c:80",
		"https://[fe80::1%25eth0]/", "x:", ":80", "..:80", "https://1.2.3.4./",
	} {
		f.Add(s, false)
		f.Add(s, true)
	}
	f.Fuzz(func(t *testing.T, s string, udp bool) {
		q, err := testQuery(s, udp)
		if err != nil {
			return
		}
		if q.Port < 1 || q.Port > 65535 {
			t.Fatalf("%q: port %d", s, q.Port)
		}
		if q.Addr.IsValid() == (q.Name != "") {
			t.Fatalf("%q: addr %v, name %q", s, q.Addr, q.Name)
		}
		if q.Addr.IsValid() && (!q.Addr.Is4() || q.Carries != "") {
			t.Fatalf("%q: addr %v carries %q", s, q.Addr, q.Carries)
		}
		if q.Name != "" && (strings.Trim(q.Name, "abcdefghijklmnopqrstuvwxyz0123456789.-_") != "" || !strings.Contains(q.Name, ".")) {
			t.Fatalf("%q: name %q", s, q.Name)
		}
		if udp && (q.Proto != "udp" || q.Carries != "") || !udp && q.Proto != "tcp" {
			t.Fatalf("%q: %+v", s, q)
		}
		if q.Carries != "" && q.Carries != egress.WhatTLS && q.Carries != egress.WhatHTTP {
			t.Fatalf("%q: carries %q", s, q.Carries)
		}
		_ = queryWords(q)
	})
}
