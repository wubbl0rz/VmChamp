package manpage

import (
	"strings"
	"testing"
)

func TestEscape(t *testing.T) {
	for in, want := range map[string]string{
		`plain`:         `plain`,
		`--verbose`:     `\-\-verbose`,
		`a\b`:           `a\eb`,
		`\fB`:           `\efB`,
		`a · b → c`:     `a \[u00B7] b \[u2192] c`,
		`"quoted" it's`: `"quoted" it's`,
	} {
		if got := escape(in); got != want {
			t.Errorf("escape(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		`.hidden`: `\&.hidden`,
		`'quote`:  `\&'quote`,
		` space`:  `\& space`,
		`a.b`:     `a.b`,
	} {
		if got := line(in); got != want {
			t.Errorf("line(%q) = %q, want %q", in, got, want)
		}
	}
	if got := quote(`say "hi"`); got != `"say \(dqhi\(dq"` {
		t.Errorf("quote: %q", got)
	}
	if got := upper(`a \fBb\fR \- \[u00B7] \e`); got != `A \fBB\fR \- \[u00B7] \e` {
		t.Errorf("upper: %q", got)
	}
}

// render renders md as the body of a page and returns the lines after
// DESCRIPTION, up to SEE ALSO.
func render(t *testing.T, md string, link func(string) string) (body, see string) {
	t.Helper()
	out := Render(Page{Name: "x", Section: 1, Summary: "s", Markdown: md, Link: link})
	_, body, ok := strings.Cut(out, ".SH DESCRIPTION\n")
	if !ok {
		t.Fatalf("no DESCRIPTION:\n%s", out)
	}
	body, see, _ = strings.Cut(body, ".SH SEE ALSO\n")
	return body, see
}

func TestRenderBlocks(t *testing.T) {
	for _, tc := range []struct{ name, md, want string }{
		{"paragraph", "one `--two`\n**three**\n.four", ".PP\none \\fB\\-\\-two\\fR\n\\fBthree\\fR\n\\&.four\n"},
		{"code", "```sh\n.start -x\n\n  'q' \\n\n```", ".PP\n.RS 4\n.nf\n\\&.start \\-x\n\\&\n\\&  'q' \\en\n.fi\n.RE\n"},
		{"headings", "x\n## Ab `c-d`\n### Sub\n#### Deep", ".PP\nx\n.SH\nAB C\\-D\n.SS\nSub\n.PP\n\\fBDeep\\fR\n"},
		{"list", "- a\n  more\n- b\n\nafter", ".IP \\(bu 2\na\nmore\n.PD 0\n.IP \\(bu 2\nb\n.PD\n.PP\nafter\n"},
		{"ordered", "1. a\n2. b", ".IP 1. 4\na\n.PD 0\n.IP 2. 4\nb\n.PD\n"},
		{"one item", "- a", ".IP \\(bu 2\na\n"},
		{"table", "| key | does |\n|---|---|\n| `a` | x |\n| b | `p|q` |", ".TP\n\\fBa\\fR\nx\n.TP\nb\n\\fBp|q\\fR\n.PP\n"},
		{"table3", "| name | effect | example |\n|---|---|---|\n| A | does | `A=1` |\n| B | also | |", ".TP\nA\n\\fIEffect:\\fR does\n.br\n\\fIExample:\\fR \\fBA=1\\fR\n.TP\nB\n\\fIEffect:\\fR also\n.PP\n"},
		{"alert", "> [!CAUTION]\n> Rough.", ".PP\n\\fBCaution:\\fR\nRough.\n"},
		{"quote", "> said", ".RS 4\n.PP\nsaid\n.RE\n"},
		{"image and comment", "![pic](https://x/y.png)\n<!-- dev\nnote -->\ntext", ".PP\ntext\n"},
		{"web link", "see [the site](https://example.com) or <b>", ".PP\nsee the site <https://example.com> or <b>\n"},
	} {
		got, _ := render(t, tc.md, nil)
		if got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

// Links to pages show their text and go into SEE ALSO, once, after the
// pages given; the page itself is left out.
func TestRenderSeeAlso(t *testing.T) {
	link := func(target string) string {
		switch target {
		case "a.md", "a.md#part":
			return "x-a(1)"
		case "self.md":
			return "x(1)"
		}
		return ""
	}
	out := Render(Page{Name: "x", Section: 1, Summary: "s", SeeAlso: []string{"y(7)"}, Link: link,
		Markdown: "[`a`](a.md), [again](a.md#part), [me](self.md), [web](https://w)"})
	if !strings.Contains(out, "\\fBa\\fR, again, me, web <https://w>\n") {
		t.Errorf("link texts:\n%s", out)
	}
	if !strings.HasSuffix(out, ".SH SEE ALSO\n.BR y (7),\n.BR x\\-a (1)\n") {
		t.Errorf("SEE ALSO:\n%s", out)
	}
}

func TestRenderHead(t *testing.T) {
	out := Render(Page{Name: "vmchamp-start", Section: 1, Summary: "start it", Date: "2026-12-09",
		Source: "vmchamp 1.0.0", Manual: "vmchamp manual", From: "guide/start.md",
		Synopsis: []string{"vmchamp start [options] [NAME | DIR]", "VAR=1 vmchamp"}, Markdown: "text"})
	want := `.\" Written by vmchamp internal manpages from guide/start.md.
.TH "VMCHAMP\-START" 1 "2026\-12\-09" "vmchamp 1.0.0" "vmchamp manual"
.nh
.ds AD l
.ad l
.SH NAME
vmchamp\-start \- start it
.SH SYNOPSIS
.nf
\fBvmchamp start\fR [options] [NAME | DIR]
VAR=1 vmchamp
.fi
.SH DESCRIPTION
.PP
text
`
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}
