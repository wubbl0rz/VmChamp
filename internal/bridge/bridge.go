package bridge

import (
	"encoding/base64"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Request is a checked request from the machine.
type Request struct {
	// Op is what it asks: "open", "forward", "unforward", "forwards",
	// "copy", "net", "notify", "confirm"; or what --serve says: "ready",
	// "rebooted".
	Op   string
	Boot string // ready, rebooted: the machine's boot id (ValidBoot)
	Path string // open: absolute, clean, checked by CheckPath
	ID   string // to answer (Answer), "" for none
	// Editor is what the request wants opened in, for Pick: "", Ask,
	// Menu or a name (a-z, not checked against Editors).
	Editor string
	// Fwds are the forwards a forward request asks for, or (only
	// HostPort) an unforward ends: at most MaxForwards, each host port
	// once.
	Fwds []Fwd
	// Net is what a net request asks for (NetRules, NetBlocked,
	// NetTest, NetAsk, NetAsked); a test's Proto (tcp or udp) and Target
	// (CheckTarget); an ask's Rule (CheckRule) and its why in Text (at
	// most MaxAskWhyIn bytes, unfiltered: AskWhy).
	Net, Proto, Target, Rule string
	// Text and Label are what a notify request wants shown, as the
	// machine sent them (at most MaxNotifyIn and MaxLabelIn bytes,
	// unfiltered: NoticeText, NoticeLabel); Label "" for none. Text is
	// also a confirm request's code, as typed (at most MaxConfirmIn).
	Text, Label string
	// Popup: the notify request asks for the host's own window
	// (Config.Popup) rather than a notice.
	Popup bool
}

// Fwd is one forward: Port of the machine to the host's
// localhost:HostPort, at least MinHostPort.
type Fwd struct{ Port, HostPort int }

// ErrNoise is what Parse returns for a line without Prefix: ignore it.
var ErrNoise = errors.New("not a protocol line")

// Parse parses one line (without "\n"). "ready" and "rebooted" give a
// Request of that Op with only Boot; a line without Prefix gives
// ErrNoise; anything malformed, or a path CheckPath or a port it refuses,
// gives another error, the latter with the ID to answer.
func Parse(line string) (Request, error) {
	rest, ok := strings.CutPrefix(line, Prefix)
	if !ok {
		return Request{}, ErrNoise
	}
	if len(line)+1 > MaxLine {
		return Request{}, errors.New("line too long")
	}
	for _, op := range []string{"ready", "rebooted"} {
		if boot, ok := strings.CutPrefix(rest, op+" "); ok {
			if !ValidBoot(boot) {
				return Request{}, errors.New("bad boot id")
			}
			return Request{Op: op, Boot: boot}, nil
		}
	}
	op, args, _ := strings.Cut(rest, " ")
	switch op {
	case "forward", "unforward", "forwards", "copy":
		return parseNumbers(op, args)
	case "net":
		return parseNet(args)
	case "notify":
		return parseNotify(args)
	case "confirm":
		return parseConfirm(args)
	}
	enc, ok := strings.CutPrefix(rest, "open ")
	if !ok {
		return Request{}, errors.New("unknown request")
	}
	enc, id, hasID := strings.Cut(enc, " ")
	id, editor, hasEditor := strings.Cut(id, " ")
	if hasID && !validID(id) {
		return Request{}, errors.New("bad id")
	}
	if hasEditor && !validEditor(editor) {
		return Request{ID: id}, errors.New("bad editor")
	}
	// DecodeString skips \r and \n, Strict only checks the padding bits:
	// only the alphabet itself, padding included, gets through.
	for i := 0; i < len(enc); i++ {
		if !isBase64(enc[i]) {
			return Request{}, errors.New("bad base64")
		}
	}
	b, err := base64.StdEncoding.Strict().DecodeString(enc)
	if err != nil {
		return Request{}, errors.New("bad base64")
	}
	p := string(b)
	if err := CheckPath(p); err != nil {
		return Request{ID: id}, err
	}
	return Request{Op: "open", Path: p, ID: id, Editor: editor}, nil
}

// parseNumbers parses the arguments of a forward, unforward, forwards or
// copy request: the ports op takes, then the id. Ports it refuses give an
// error that names each of them, and the Request's Op and ID only.
func parseNumbers(op, args string) (Request, error) {
	f := strings.Split(args, " ")
	id, nums := f[len(f)-1], f[:len(f)-1]
	ok := validID(id) && !slices.Contains(nums, "")
	switch op {
	case "forward":
		ok = ok && len(nums) >= 2 && len(nums)%2 == 0 && len(nums) <= 2*MaxForwards
	case "unforward":
		ok = ok && len(nums) >= 1 && len(nums) <= MaxForwards
	default:
		ok = ok && len(nums) == 0
	}
	if !ok {
		return Request{}, errors.New("bad " + op + " request")
	}
	req := Request{Op: op, ID: id}
	var bad []string
	ports := make([]int, len(nums))
	for i, s := range nums {
		p, ok := port(s)
		if !ok {
			bad = append(bad, fmt.Sprintf("%.6q is not a port (1-65535)", s))
		}
		ports[i] = p
	}
	if bad != nil {
		return req, errors.New(strings.Join(bad, "; "))
	}
	seen := map[int]bool{}
	for i := 0; i < len(ports); {
		var fw Fwd
		if op == "forward" {
			fw = Fwd{Port: ports[i], HostPort: ports[i+1]}
			i += 2
		} else {
			fw = Fwd{HostPort: ports[i]}
			i++
		}
		switch h := fw.HostPort; {
		case h < MinHostPort && fw.Port != 0:
			bad = append(bad, fmt.Sprintf("host port %d is below %d; give a higher one as HOSTPORT:%d", h, MinHostPort, fw.Port))
		case h < MinHostPort:
			bad = append(bad, fmt.Sprintf("host port %d is below %d", h, MinHostPort))
		case seen[h]:
			bad = append(bad, fmt.Sprintf("host port %d is given twice", h))
		}
		seen[fw.HostPort] = true
		req.Fwds = append(req.Fwds, fw)
	}
	if bad != nil {
		return Request{Op: op, ID: id}, errors.New(strings.Join(bad, "; "))
	}
	return req, nil
}

// parseNet parses the arguments of a net request: "rules <id>",
// "blocked <id>", "test <tcp|udp> <base64 target> <id>", "ask <base64
// rule> <base64 why or -> <id>" or "asked <id>".
func parseNet(args string) (Request, error) {
	f := strings.Split(args, " ")
	id := f[len(f)-1]
	if !validID(id) {
		return Request{}, errors.New("bad net request")
	}
	req := Request{Op: "net", ID: id, Net: f[0]}
	switch {
	case (f[0] == NetRules || f[0] == NetBlocked || f[0] == NetAsked) && len(f) == 2:
		return req, nil
	case f[0] == NetAsk && len(f) == 4:
		return parseAsk(req, f[1], f[2])
	case f[0] == NetTest && len(f) == 4 && (f[1] == "tcp" || f[1] == "udp"):
	default:
		return Request{}, errors.New("bad net request")
	}
	req.Proto = f[1]
	enc := f[2]
	for i := 0; i < len(enc); i++ {
		if !isBase64(enc[i]) {
			return Request{}, errors.New("bad base64")
		}
	}
	b, err := base64.StdEncoding.Strict().DecodeString(enc)
	if err != nil {
		return Request{}, errors.New("bad base64")
	}
	if err := CheckTarget(string(b)); err != nil {
		return Request{Op: "net", ID: id}, err
	}
	req.Target = string(b)
	return req, nil
}

// parseAsk reads a net ask's rule and why into req.
func parseAsk(req Request, rule, why string) (Request, error) {
	r, err := decode64(rule, MaxAskRule)
	if err != nil {
		return Request{Op: "net", ID: req.ID}, fmt.Errorf("the rule: %v", err)
	}
	if err := CheckRule(r); err != nil {
		return Request{Op: "net", ID: req.ID}, err
	}
	req.Rule = r
	if why != "-" {
		if req.Text, err = decode64(why, MaxAskWhyIn); err != nil {
			return Request{Op: "net", ID: req.ID}, fmt.Errorf("the why: %v", err)
		}
	}
	return req, nil
}

// CheckRule accepts what vmchamp-info filter ask may carry as a rule: 1
// to MaxAskRule bytes of printable ASCII and spaces (a rule is ASCII);
// the host reads it further (egress, Rule.Wide).
func CheckRule(r string) error {
	if strings.TrimSpace(r) == "" || len(r) > MaxAskRule {
		return fmt.Errorf("a rule is 1 to %d bytes", MaxAskRule)
	}
	for i := 0; i < len(r); i++ {
		if r[i] < ' ' || r[i] >= 0x7f {
			return errors.New("a rule is printable ASCII")
		}
	}
	return nil
}

// AskWhy is what of an ask's why the user sees: as NoticeText, at most
// MaxAskWhy runes; "" if nothing is left.
func AskWhy(t string) string {
	return clip(cleanLine(t), MaxAskWhy)
}

// parseNotify parses the arguments of a notify request: "<base64 text>
// <base64 label or -> <id>", then "popup" for the host's own window.
func parseNotify(args string) (Request, error) {
	f := strings.Split(args, " ")
	pop := len(f) == 4 && f[3] == "popup"
	if pop {
		f = f[:3]
	}
	if len(f) != 3 || !validID(f[2]) {
		return Request{}, errors.New("bad notify request")
	}
	text, err := decode64(f[0], MaxNotifyIn)
	if err != nil {
		return Request{}, err
	}
	label := ""
	if f[1] != "-" {
		if label, err = decode64(f[1], MaxLabelIn); err != nil {
			return Request{}, err
		}
	}
	return Request{Op: "notify", ID: f[2], Text: text, Label: label, Popup: pop}, nil
}

// MaxConfirmIn is the most bytes of a confirm request's code.
const MaxConfirmIn = 64

// parseConfirm parses the arguments of a confirm request: "<base64 code>
// <id>".
func parseConfirm(args string) (Request, error) {
	f := strings.Split(args, " ")
	if len(f) != 2 || !validID(f[1]) {
		return Request{}, errors.New("bad confirm request")
	}
	code, err := decode64(f[0], MaxConfirmIn)
	if err != nil {
		return Request{ID: f[1]}, err
	}
	return Request{Op: "confirm", ID: f[1], Text: code}, nil
}

// decode64 decodes the standard base64 (with padding) enc, which must
// be at most max bytes decoded.
func decode64(enc string, max int) (string, error) {
	for i := 0; i < len(enc); i++ {
		if !isBase64(enc[i]) {
			return "", errors.New("bad base64")
		}
	}
	if base64.StdEncoding.DecodedLen(len(enc)) > max+2 {
		return "", errors.New("too long")
	}
	b, err := base64.StdEncoding.Strict().DecodeString(enc)
	switch {
	case err != nil:
		return "", errors.New("bad base64")
	case len(b) > max:
		return "", errors.New("too long")
	}
	return string(b), nil
}

// CheckTarget accepts what vmchamp-info test may ask about: 1 to
// MaxTarget printable ASCII bytes without a space (a URL, a name,
// name:port, address:port); the host reads it further, as vmchamp
// filter test does.
func CheckTarget(t string) error {
	if t == "" || len(t) > MaxTarget {
		return fmt.Errorf("a target is 1 to %d bytes", MaxTarget)
	}
	for i := 0; i < len(t); i++ {
		if t[i] <= ' ' || t[i] >= 0x7f {
			return errors.New("a target is printable ASCII without spaces")
		}
	}
	return nil
}

// port parses a port: 1 to 65535, decimal digits, no leading zero.
func port(s string) (int, bool) {
	if s == "" || len(s) > 5 || s[0] == '0' {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = 10*n + int(s[i]-'0')
	}
	return n, n <= 65535
}

// AnswerText is the line that answers request id with ok and text to
// print.
func AnswerText(id, text string) string {
	return Prefix + "done " + id + " ok " + base64.StdEncoding.EncodeToString([]byte(text)) + "\n"
}

// Choose is the line that answers request id with the editors to choose
// from (see Pick).
func Choose(id string, names []string) string {
	return Prefix + "done " + id + " choose " + strings.Join(names, " ") + "\n"
}

// validEditor: Ask or what could be a name of Editors; Pick knows which.
func validEditor(e string) bool {
	if e == "" || len(e) > MaxEditor {
		return false
	}
	for i := 0; i < len(e); i++ {
		if e[i] < 'a' || e[i] > 'z' {
			return false
		}
	}
	return true
}

// Answer is the line that answers request id (not ""): ok without err,
// else what err says.
func Answer(id string, err error) string {
	if err == nil {
		return Prefix + "done " + id + " ok\n"
	}
	return Prefix + "done " + id + " err " + base64.StdEncoding.EncodeToString([]byte(err.Error())) + "\n"
}

// ValidBoot tells whether s is a boot id as the kernel gives it
// (/proc/sys/kernel/random/boot_id): a UUID, lower case hex.
func ValidBoot(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return false
			}
		}
	}
	return true
}

func validID(id string) bool {
	if id == "" || len(id) > MaxID {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return true
}

func isBase64(c byte) bool {
	return 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' ||
		c == '+' || c == '/' || c == '='
}

// CheckPath accepts only an absolute, clean (path.Clean), valid UTF-8 path
// of at most MaxPath bytes without control characters. Any such path of
// the machine may be opened, / too: the editor opens it in the machine
// over ssh, not on the host.
func CheckPath(p string) error {
	switch {
	case len(p) > MaxPath:
		return errors.New("path too long")
	case !utf8.ValidString(p):
		return errors.New("path is not UTF-8")
	case strings.IndexFunc(p, unicode.IsControl) >= 0:
		// C0 (NUL, \n, \r, ESC, …), DEL and C1.
		return errors.New("control character in path")
	case !path.IsAbs(p):
		return errors.New("path is not absolute")
	case path.Clean(p) != p:
		return errors.New("path is not clean")
	}
	return nil
}
