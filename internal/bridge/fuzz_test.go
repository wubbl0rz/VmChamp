package bridge

// Fuzz targets of what the machine sends the bridge, beside FuzzParse
// (open): from the security review before v0.1.0-beta.2.

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// FuzzParseOps: every request Parse accepts is within the protocol's
// bounds: ports 1-65535, host ports at least MinHostPort and each once,
// at most MaxForwards; a notify text and label within MaxNotifyIn and
// MaxLabelIn; a net test target CheckTarget's; a net ask rule CheckRule's and
// its why, as the user sees it (AskWhy), one line within MaxAskWhy;
// an id validID's.
func FuzzParseOps(f *testing.F) {
	for _, s := range []string{
		Prefix + "forward 8080 8080 12",
		Prefix + "forward 3000 13000 5173 15173 99",
		Prefix + "forward 80 80 1",
		Prefix + "forward 8080 8080 8081 8080 1",
		Prefix + "unforward 8080 9090 7",
		Prefix + "forwards 3",
		Prefix + "copy 4242",
		Prefix + "net rules 1",
		Prefix + "net blocked 2",
		Prefix + "net test tcp " + b64("github.com:443") + " 3",
		Prefix + "net test udp " + b64("1.1.1.1:53") + " 3",
		Prefix + "net ask " + b64("allow name/https pypi.org:@https") + " " + b64("pip install\x1b[31m x") + " 4",
		Prefix + "net ask " + b64("allow ip/tcp 1.2.3.4:22") + " - 4",
		Prefix + "net ask " + b64("allow\tx") + " - 4",
		Prefix + "net asked 6",
		Prefix + "notify " + b64("build done") + " - 5",
		Prefix + "notify " + b64("x\x1b]777;y") + " " + b64("t;i") + " 5",
		Prefix + "open " + b64("/work") + " 1 zed",
		Prefix + "rebooted 0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, line string) {
		req, err := Parse(line)
		if req.ID != "" && !validID(req.ID) {
			t.Fatalf("%q: id %q", line, req.ID)
		}
		if err != nil {
			if len(req.Fwds) > 0 || req.Text != "" || req.Target != "" {
				t.Fatalf("error %v with request %+v", err, req)
			}
			return
		}
		switch req.Op {
		case "open", "ready", "rebooted":
		case "forward", "unforward", "forwards", "copy":
			if req.ID == "" || len(req.Fwds) > MaxForwards {
				t.Fatalf("%q: %+v", line, req)
			}
			seen := map[int]bool{}
			for _, fw := range req.Fwds {
				if fw.HostPort < MinHostPort || fw.HostPort > 65535 || seen[fw.HostPort] {
					t.Fatalf("%q: host port %d", line, fw.HostPort)
				}
				seen[fw.HostPort] = true
				if req.Op == "forward" && (fw.Port < 1 || fw.Port > 65535) {
					t.Fatalf("%q: port %d", line, fw.Port)
				}
			}
		case "net":
			if req.Net == NetTest {
				if CheckTarget(req.Target) != nil || req.Proto != "tcp" && req.Proto != "udp" {
					t.Fatalf("%q: %+v", line, req)
				}
			} else if req.Net == NetAsk {
				if CheckRule(req.Rule) != nil || len(req.Text) > MaxAskWhyIn {
					t.Fatalf("%q: %+v", line, req)
				}
				why := AskWhy(req.Text)
				if utf8.RuneCountInString(why) > MaxAskWhy || strings.ContainsFunc(why, unicode.IsControl) {
					t.Fatalf("%q: why %q", line, why)
				}
			} else if req.Net != NetRules && req.Net != NetBlocked && req.Net != NetAsked {
				t.Fatalf("%q: %+v", line, req)
			}
		case "notify":
			if req.ID == "" || len(req.Text) > MaxNotifyIn || len(req.Label) > MaxLabelIn {
				t.Fatalf("%q: %d, %d bytes", line, len(req.Text), len(req.Label))
			}
		default:
			t.Fatalf("%q: op %q", line, req.Op)
		}
	})
}

// FuzzNotice: whatever the machine sends as a notice, what reaches the
// host's terminal (osc777) is one OSC 777 sequence: one ESC at its
// start, ST at its end, no other control character, and exactly the
// three ";" of its fields; title and body within their lengths, without
// format characters or blank letters, nothing to start or end another
// sequence (C0, DEL, C1).
func FuzzNotice(f *testing.F) {
	for _, s := range [][2]string{
		{"build done", ""},
		{"a\x1b]0;title\x07b", "lab;el"},
		{"\u009b31mred\u009c", "‮evil"},
		{"line\r\nnext x", "́mark"},
		{"\xff\xfe", "ㅤ"},
		{strings.Repeat("é", 300), strings.Repeat("x;", 40)},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, text, label string) {
		body := NoticeText(text)
		l := NoticeLabel(label)
		if utf8.RuneCountInString(body) > MaxNotify || utf8.RuneCountInString(l) > MaxLabel {
			t.Fatalf("too long: %q, %q", body, l)
		}
		if strings.Contains(l, ";") {
			t.Fatalf("label %q has ;", l)
		}
		for _, s := range []string{body, l} {
			if !utf8.ValidString(s) || s != strings.TrimSpace(s) {
				t.Fatalf("%q", s)
			}
			for i, r := range s {
				if unicode.IsControl(r) || isFormat(r) || ui.Blank(r) || i == 0 && unicode.Is(unicode.M, r) {
					t.Fatalf("%q: %U at %d", s, r, i)
				}
			}
		}
		seq := osc777(NoticeTitle("m", l), body)
		inner, ok := strings.CutPrefix(seq, "\x1b]777;notify;")
		if !ok {
			t.Fatalf("%q", seq)
		}
		inner, ok = strings.CutSuffix(inner, "\x1b\\")
		if !ok || strings.Count(inner, ";") != 1 {
			t.Fatalf("%q", seq)
		}
		for _, r := range inner {
			if unicode.IsControl(r) {
				t.Fatalf("%q: %U", seq, r)
			}
		}
		if body != "" && escapeMarkup(body) != "" && strings.ContainsAny(escapeMarkup(body), "<>") {
			t.Fatalf("markup in %q", escapeMarkup(body))
		}
	})
}

// FuzzCopyText: what the copy checks let through (control, format,
// blank, then Trim and loneCR as copy has them) has no character that
// could end a bracketed paste or hide text: no C0 but tab and line
// ends, no DEL, C1, format character or blank letter, no lone CR, no
// line end at its end; lineCount counts each line once.
func FuzzCopyText(f *testing.F) {
	for _, s := range []string{"echo hi\n", "a\r\nb\r\n", "x\x1b[201~y", "a‮b", "́x", "one\rtwo", "ㅤ", "tab\there\n\n"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if !utf8.Valid(b) {
			return
		}
		if _, at := control(b); at >= 0 {
			return
		}
		if _, at := format(b); at >= 0 {
			return
		}
		if _, at := blank(b); at >= 0 {
			return
		}
		b = Trim(b)
		if loneCR(b) >= 0 {
			return
		}
		s := string(b)
		if strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\r") {
			t.Fatalf("%q ends in a line end", s)
		}
		for i, r := range s {
			if r == '\r' && !strings.HasPrefix(s[i:], "\r\n") {
				t.Fatalf("%q: lone CR at %d", s, i)
			}
			if r != '\t' && r != '\n' && r != '\r' && unicode.IsControl(r) || isFormat(r) || ui.Blank(r) {
				t.Fatalf("%q: %U at %d", s, r, i)
			}
		}
		if n := lineCount(b); n != strings.Count(s, "\n")+1 {
			t.Fatalf("%q: %d lines", s, n)
		}
	})
}
