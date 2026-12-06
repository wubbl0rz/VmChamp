package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestParseNet(t *testing.T) {
	enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	for _, c := range []struct {
		line         string
		net, proto   string
		target, id   string
		err, errNoID bool
	}{
		{line: "net rules 12", net: NetRules, id: "12"},
		{line: "net blocked 3", net: NetBlocked, id: "3"},
		{line: "net test tcp " + enc("https://pypi.org/x") + " 4", net: NetTest, proto: "tcp", target: "https://pypi.org/x", id: "4"},
		{line: "net test udp " + enc("10.0.0.1:53") + " 4", net: NetTest, proto: "udp", target: "10.0.0.1:53", id: "4"},
		{line: "net rules", err: true, errNoID: true},
		{line: "net rules x", err: true, errNoID: true},
		{line: "net rules 1 2", err: true, errNoID: true},
		{line: "net write 1", err: true, errNoID: true},
		{line: "net test icmp " + enc("x.org") + " 4", err: true, errNoID: true},
		{line: "net test tcp !!! 4", err: true, errNoID: true},
		{line: "net test tcp " + enc("a b") + " 4", err: true, id: "4"},
		{line: "net test tcp " + enc("x\n") + " 4", err: true, id: "4"},
		{line: "net test tcp " + enc(strings.Repeat("x", MaxTarget+1)) + " 4", err: true, id: "4"},
		{line: "net test tcp  4", err: true, id: "4"},
	} {
		req, err := Parse(Prefix + c.line)
		if (err != nil) != c.err {
			t.Errorf("%q: %v", c.line, err)
			continue
		}
		if c.errNoID && req.ID != "" {
			t.Errorf("%q: id %q", c.line, req.ID)
		}
		if !c.errNoID && (req.ID != c.id || req.Net != c.net && !c.err || req.Proto != c.proto && !c.err || req.Target != c.target) {
			t.Errorf("%q: %+v", c.line, req)
		}
	}
}

// netServer is a server as Run makes it, with Net.
func netServer(net func(context.Context, Request) (string, error)) *server {
	s := &server{c: Config{Net: net}, log: &logger{w: io.Discard}, opens: newLimiter(openBurst, openRate),
		nets: newLimiter(netBurst, netRate), fwds: map[int]*forward{}, served: newGate(), fwdCtx: context.Background()}
	return s
}

// Net requests are answered with Net's text; an error, one too long,
// too many at once and a bridge without Net are refused.
func TestServeNet(t *testing.T) {
	var asked []Request
	s := netServer(func(_ context.Context, req Request) (string, error) {
		asked = append(asked, req)
		switch req.Target {
		case "big.org":
			return strings.Repeat("x", MaxNetAnswer+1), nil
		case "bad":
			return "", errors.New("bad: not a URL")
		}
		return `{"ok":true}`, nil
	})
	in := readyLine + "\n" + Prefix + "net rules 1\n" +
		Prefix + "net test tcp " + base64.StdEncoding.EncodeToString([]byte("big.org")) + " 2\n" +
		Prefix + "net test tcp " + base64.StdEncoding.EncodeToString([]byte("bad")) + " 3\n"
	for range netBurst {
		in += Prefix + "net blocked 4\n"
	}
	var out bytes.Buffer
	s.serve(strings.NewReader(in), &out)
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 3+netBurst {
		t.Fatalf("answers %q", lines)
	}
	if lines[0] != strings.TrimSuffix(AnswerText("1", `{"ok":true}`), "\n") {
		t.Errorf("rules: %q", lines[0])
	}
	for i, want := range []string{"the answer is too long", "bad: not a URL"} {
		if lines[i+1] != strings.TrimSuffix(Answer(string(rune('2'+i)), errors.New(want)), "\n") {
			t.Errorf("answer %d: %q, want err %q", i+2, lines[i+1], want)
		}
	}
	if last := lines[len(lines)-1]; last != strings.TrimSuffix(Answer("4", errors.New("too many requests, try again in a moment")), "\n") {
		t.Errorf("past the burst: %q", last)
	}
	if len(asked) != 3+netBurst-3 {
		t.Errorf("asked %d times", len(asked))
	}

	s = netServer(nil)
	out.Reset()
	s.serve(strings.NewReader(readyLine+"\n"+Prefix+"net rules 1\n"), &out)
	if !strings.HasPrefix(out.String(), Prefix+"done 1 err ") {
		t.Errorf("without Net: %q", out.String())
	}
}
