package tools

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
)

// TestGPUViewClipText builds gpuview/cliptext_test.c (what of a machine's
// copy vmchamp-gpuview puts into the host's clipboard, gpuview/cliptext.h)
// with the host's C compiler, runs its cases, checks that its tables are Go's
// unicode tables, and that it takes and refuses what bridge.CheckText does:
// every code point in the middle of a text, at its start and after a line
// end, and some broken UTF-8 and carriage returns.
func TestGPUViewClipText(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	bin := filepath.Join(t.TempDir(), "cliptext_test")
	if out, err := exec.Command(cc, "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror", "-o", bin, "gpuview/cliptext_test.c").CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, out)
	}
	if out, err := exec.Command(bin).CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("%v\n%s", err, out)
	}

	h, err := os.ReadFile("gpuview/cliptext.h")
	if err != nil {
		t.Fatal(err)
	}
	const begin, end = "/* BEGIN TABLES (generated: gpuview_cliptext_test.go) */\n", "/* END TABLES */\n"
	i, j := bytes.Index(h, []byte(begin)), bytes.Index(h, []byte(end))
	if want := clipTextTables(); i < 0 || j < i || string(h[i+len(begin):j]) != want {
		t.Fatalf("gpuview/cliptext.h: the tables between BEGIN TABLES and END TABLES are not Go's (Unicode %s); they are:\n%s", unicode.Version, want)
	}

	var texts [][]byte
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		s := string(r)
		texts = append(texts, []byte("a"+s+"b"), []byte(s), []byte("x\n"+s+"\r"))
	}
	const acute = "\xcc\x81" // U+0301, a combining mark
	for _, s := range []string{"\r", "\r\r", "a\rb", "a\r\r\n", "\r\nx", "\n\r", "a\xff", "\xc0\x80", "\xe0\x9f\xbf",
		"\xed\xbf\xbf", "\xf0\x8f\xbf\xbf", "\xf4\x90\x80\x80", "\xf8\x88\x80\x80\x80", "\xe2\x82", "\xe2\x82a", "\x80a",
		"e" + acute + "\n" + acute, "\t" + acute, " " + acute, "\r\n" + acute} {
		texts = append(texts, []byte(s))
	}
	var in bytes.Buffer
	for _, b := range texts {
		binary.Write(&in, binary.LittleEndian, uint32(len(b)))
		in.Write(b)
	}
	cmd := exec.Command(bin, "check")
	cmd.Stdin = &in
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("cliptext_test check: %v", err)
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	bad := 0
	for k, b := range texts {
		if !sc.Scan() {
			t.Fatalf("cliptext_test check: %d answers for %d texts", k, len(texts))
		}
		got, want := sc.Text(), "-"
		if keep, err := bridge.CheckText(b); err == nil {
			want = "+ " + strconv.Itoa(len(keep))
		}
		if got != want {
			if bad++; bad <= 20 {
				t.Errorf("%q (valid UTF-8 %v): C says %q, CheckText %q", b, utf8.Valid(b), got, want)
			}
		}
	}
	if bad > 20 {
		t.Errorf("and %d more", bad-20)
	}
}

// clipTextTables is what goes between gpuview/cliptext.h's BEGIN TABLES and
// END TABLES: Go's Cf without the joiners U+200C/U+200D, and M, as ranges.
func clipTextTables() string {
	var b strings.Builder
	fmt.Fprintf(&b, "// Unicode %s (Go's unicode.Version); Cf without U+200C/U+200D, and M\n", unicode.Version)
	dump := func(name string, t *unicode.RangeTable, skip func(rune) bool) {
		var rs [][2]rune
		for r := rune(0); r <= unicode.MaxRune; r++ {
			if !unicode.Is(t, r) || skip(r) {
				continue
			}
			if n := len(rs); n > 0 && rs[n-1][1] == r-1 {
				rs[n-1][1] = r
			} else {
				rs = append(rs, [2]rune{r, r})
			}
		}
		fmt.Fprintf(&b, "static const uint32_t %s[][2] = {\n", name)
		for i, r := range rs {
			if i%4 == 0 {
				b.WriteString("\t")
			}
			fmt.Fprintf(&b, "{ 0x%04X, 0x%04X },", r[0], r[1])
			if i%4 == 3 || i == len(rs)-1 {
				b.WriteString("\n")
			} else {
				b.WriteString(" ")
			}
		}
		b.WriteString("};\n")
	}
	dump("cliptext_cf", unicode.Cf, func(r rune) bool { return r == 0x200C || r == 0x200D })
	dump("cliptext_m", unicode.M, func(rune) bool { return false })
	return b.String()
}
