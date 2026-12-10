package bridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/secret"
)

// How long the user has to answer a secret question; how long a "10 min"
// grant lasts; how long a name is refused without asking after a no or a
// timeout.
const SecretWait, SecretGrant, SecretCooldown = 120 * time.Second, 10 * time.Minute, 60 * time.Second

// Secret questions: at most SecretOpen open at once per machine, one per
// name; requests SecretBurst at once, then SecretRate a second (one every
// 10 s), refused ones included.
const SecretOpen, SecretBurst, SecretRate = 3, 3, 0.1

// secretWait is SecretWait, shorter in tests.
var secretWait = SecretWait

// secretPutWait bounds the ssh that puts the content into the machine.
var secretPutWait = 15 * time.Second

// Choice is an answer to a secret question.
type Choice string

const (
	ChoiceOnce Choice = "once" // this read only
	Choice10m  Choice = "10m"  // this read and any for SecretGrant
	ChoiceStop Choice = "stop" // this read and any until the machine stops
	ChoiceDeny Choice = "deny"
)

// SecretAnswer is a Choice and who gave it ("desktop", "pending").
type SecretAnswer struct {
	Choice Choice
	By     string
	Note   string // "dismissed" for a desktop notice closed without a button
}

// Question is what the user is asked: Machine (Network, project dir
// Project) wants Name (Comment), the file Path, or From another source
// (secret.Checked.From); Claim is what the machine says asks, cleaned
// (NoticeText); "" for none.
type Question struct {
	ID       string    `json:"id"`
	Machine  string    `json:"machine"`
	Project  string    `json:"project,omitempty"`
	Network  string    `json:"network,omitempty"`
	Name     string    `json:"name"`
	Comment  string    `json:"comment,omitempty"`
	Path     string    `json:"path,omitempty"`
	From     string    `json:"from,omitempty"`
	Claim    string    `json:"claim,omitempty"`
	Asked    time.Time `json:"asked"`
	Deadline time.Time `json:"deadline"`
}

// Grant is a name a machine may read without asking until Until, or
// until it stops (Stop).
type Grant struct {
	Name  string    `json:"name"`
	Until time.Time `json:"until,omitzero"`
	Stop  bool      `json:"stop,omitempty"`
}

// SecretConfig is what a bridge needs to serve vmchamp-secret.
type SecretConfig struct {
	// List is the project's list, read at each request so changes apply
	// at once.
	List func() ([]secret.Entry, error)
	// Check and Read are secret.Rules' for the host. Their
	// secret.HostError texts stay on the host.
	Check func(secret.Entry) (secret.Checked, error)
	Read  func(context.Context, secret.Entry, secret.Checked) ([]byte, error)
	// Put is the argv of an ssh that runs `vmchamp-open --secret-put id`
	// in the machine: its stdin goes into the file vmchamp-secret id
	// waits for.
	Put func(id string) []string
	// Ask asks q on the desktop with buttons: the answer comes on ans
	// once, which closes without one when ctx ends first (the notice is
	// then taken back). nil ans: not shown, why says why. nil Ask: no
	// desktop.
	Ask func(ctx context.Context, q Question) (ans <-chan SecretAnswer, why string)
	// Network is the machine's network mode, for the question.
	Network func() string
	// Project is the project dir as the user knows it (~), "" for
	// scratch.
	Project string
}

// secrets is a bridge's secret state: open questions, grants, refusals.
type secrets struct {
	mu     sync.Mutex
	lim    *limiter
	open   map[string]*pendingQ // by name
	grants map[string]grantOf   // by name
	cool   map[string]time.Time // by name: refused without asking until
	busy   map[string]bool      // by name: being read now (one read at a time)
}

type pendingQ struct {
	q       Question
	answer  chan SecretAnswer // 1 buffered: decide's
	mu      sync.Mutex
	decided bool
}

// decide gives p the answer a unless it has one: the first answer wins,
// from the desktop or the pending command. false: too late.
func (p *pendingQ) decide(a SecretAnswer) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.decided {
		return false
	}
	p.decided = true
	p.answer <- a
	return true
}

// close takes no answer any more; false if it has one.
func (p *pendingQ) close() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.decided {
		return false
	}
	p.decided = true
	return true
}

// grantOf is a Grant with what it was given for: a changed source or
// comment of the name ends it.
type grantOf struct {
	Grant
	source, comment string
}

func newSecrets() *secrets {
	return &secrets{lim: newLimiter(SecretBurst, SecretRate), open: map[string]*pendingQ{}, grants: map[string]grantOf{}, cool: map[string]time.Time{}, busy: map[string]bool{}}
}

// valid tells whether g still holds at now for e.
func (g grantOf) valid(e secret.Entry, now time.Time) bool {
	return g.source == e.Kind()+" "+e.Source() && g.comment == e.Comment && (g.Stop || now.Before(g.Until))
}

// reply writes line to the session that serves now; none: dropped.
func (s *server) reply(line string) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if s.out == nil {
		s.log.requestf("dropped an answer: no session serves the machine now")
		return
	}
	s.out.Write([]byte(line))
}

// setOut makes w (nil: none) the writer reply writes to.
func (s *server) setOut(w *answers) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	s.out = w
}

// secretsList answers a secrets request: the names with comments.
func (s *server) secretsList(req Request) (string, error) {
	sc := s.c.Secret
	if sc == nil || sc.List == nil {
		return "", errors.New("this vmchamp on the host reads no secrets")
	}
	if !s.nets.allow(s.now()) {
		s.log.requestf("dropped secrets request %s: too many requests", req.ID)
		return "", errors.New("too many requests, try again in a moment")
	}
	es, err := sc.List()
	if err != nil {
		s.log.requestf("secrets request %s: %v", req.ID, err)
		return "", errors.New("the project's list of secrets on the host does not read")
	}
	var b strings.Builder
	for _, e := range es {
		fmt.Fprintf(&b, "%s\t%s\n", e.Name, e.Comment)
	}
	return b.String(), nil
}

// secretReq handles a secret request: it refuses at once, gives under a
// grant, or asks the user in a goroutine of its own. Every outcome is a
// log line; the content never is.
func (s *server) secretReq(req Request) {
	id, name := req.ID, req.Secret
	claim := NoticeText(req.Claim)
	who := ""
	if claim != "" {
		who = fmt.Sprintf(" (the machine says: %q)", claim)
	}
	no := func(why, text string) {
		s.log.requestf("secret request %s: %s%s: %s (%s)", id, name, who, why, text)
		s.reply(SecretNo(id, why, ForMachine(text)))
	}
	sc := s.c.Secret
	if sc == nil || sc.List == nil {
		no(SecretError, "this vmchamp on the host reads no secrets")
		return
	}
	st := s.sec
	now := s.now()
	st.mu.Lock()
	ok := st.lim.allow(now)
	st.mu.Unlock()
	if !ok {
		no(SecretLimit, fmt.Sprintf("too many requests: %d at once, then one every %s", SecretBurst, time.Duration(float64(time.Second)/SecretRate)))
		return
	}
	es, err := sc.List()
	if err != nil {
		s.log.requestf("secret request %s: the list: %v", id, err)
		no(SecretError, "the project's list of secrets on the host does not read")
		return
	}
	e, found := secret.Find(es, name)
	if !found {
		no(SecretUnknown, "no secret "+name+" in this project's list: the user adds it on the host (vmchamp secret add)")
		return
	}
	st.mu.Lock()
	until, cooling := st.cool[name]
	cooling = cooling && now.Before(until)
	busy, reading := st.open[name] != nil, st.busy[name]
	full := len(st.open) >= SecretOpen
	g, granted := st.grants[name]
	if granted && !g.valid(e, now) {
		delete(st.grants, name)
		granted = false
	}
	st.mu.Unlock()
	switch {
	case cooling:
		no(SecretDenied, fmt.Sprintf("asked again too soon after a no: wait %s", until.Sub(now).Round(time.Second)))
		return
	case reading:
		no(SecretBusy, "another request for "+name+" is being read: ask again in a moment")
		return
	case busy:
		no(SecretBusy, "another request for "+name+" is open: if that was not you, deny it on the host")
		return
	case full:
		no(SecretBusy, fmt.Sprintf("%d questions are open already", SecretOpen))
		return
	}
	checked, err := sc.Check(e)
	if err != nil {
		s.refused(id, name, who, "", err)
		return
	}
	if granted {
		go s.secretGive(id, e, checked, "under the grant "+grantText(g.Grant), who, true)
		return
	}
	q := Question{ID: id, Machine: s.c.Name, Project: sc.Project, Name: name, Comment: e.Comment, Path: checked.Path, From: checked.From, Claim: claim, Asked: now, Deadline: now.Add(secretWait)}
	if sc.Network != nil {
		q.Network = sc.Network()
	}
	p := &pendingQ{q: q, answer: make(chan SecretAnswer, 1)}
	st.mu.Lock()
	st.open[name] = p
	st.mu.Unlock()
	go s.secretAsk(p, e, checked, who)
}

// grantText is g for the user: "until 15:42" or "until the machine stops".
func grantText(g Grant) string {
	if g.Stop {
		return "until the machine stops"
	}
	return "until " + g.Until.Format("15:04")
}

// secretAsk asks the user p's question and acts on the first answer.
func (s *server) secretAsk(p *pendingQ, e secret.Entry, checked secret.Checked, who string) {
	q, sc, st := p.q, s.c.Secret, s.sec
	done := func() {
		st.mu.Lock()
		if st.open[q.Name] == p {
			delete(st.open, q.Name)
		}
		st.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(s.fwdCtx, secretWait)
	defer cancel()
	var desk <-chan SecretAnswer
	why := "no desktop"
	if sc.Ask != nil {
		desk, why = sc.Ask(ctx, q)
	}
	ways := []string{WayDesktop, WayPending}
	if desk == nil {
		// The pending command alone, and a plain notice to say so.
		way := NoticeNone
		if s.c.Notice != nil {
			var nwhy string
			way, nwhy = s.c.Notice(NoticeTitle(q.Machine, ""), "asks for "+q.Name+": answer on the host with vmchamp secret pending")
			why += "; " + nwhy
		}
		if way == NoticeNone {
			done()
			s.log.requestf("secret request %s: %s%s: nobody to ask (%s)", q.ID, q.Name, who, why)
			s.reply(SecretNo(q.ID, SecretNobody, "nobody to ask on the host: no desktop notice, no terminal to tell"))
			return
		}
		ways = []string{WayNotice, WayPending}
	}
	where := "file " + q.Path
	if q.Path == "" {
		where = "from " + q.From
	}
	s.log.requestf("secret request %s: %s%s: asking (%s), %s", q.ID, q.Name, who, strings.Join(ways, ", "), where)
	s.reply(SecretAsking(q.ID, ways))
	if desk != nil {
		go func() {
			a, ok := <-desk
			if !ok {
				if ctx.Err() != nil {
					return // withdrawn: answered elsewhere, or time is up
				}
				a = SecretAnswer{Choice: ChoiceDeny, By: WayDesktop, Note: "the notice went away"}
			}
			p.decide(a)
		}()
	}
	var a SecretAnswer
	select {
	case a = <-p.answer:
	case <-ctx.Done():
		if !p.close() {
			a = <-p.answer
		}
	}
	done()
	cancel() // takes the desktop notice back
	if a.Choice == "" {
		if s.fwdCtx.Err() != nil {
			s.log.requestf("secret request %s: %s: no answer, the bridge ends", q.ID, q.Name)
			return
		}
		s.cooldown(q.Name)
		s.log.requestf("secret request %s: %s: no answer in %s, denied", q.ID, q.Name, secretWait)
		s.reply(SecretNo(q.ID, SecretTimeout, fmt.Sprintf("nobody answered in %s", secretWait)))
		return
	}
	if a.Choice == ChoiceDeny {
		s.cooldown(q.Name)
		how := "by the user"
		if a.Note != "" {
			how = "(" + a.Note + ")"
		}
		s.log.requestf("secret request %s: %s denied %s (%s)", q.ID, q.Name, how, a.By)
		text := "the user said no"
		if a.Note != "" {
			text += " (" + a.Note + ")"
		}
		s.reply(SecretNo(q.ID, SecretDenied, text))
		return
	}
	how := "once"
	if a.Choice == Choice10m || a.Choice == ChoiceStop {
		g := grantOf{Grant: Grant{Name: q.Name, Stop: a.Choice == ChoiceStop}, source: e.Kind() + " " + e.Source(), comment: e.Comment}
		if !g.Stop {
			g.Until = s.now().Add(SecretGrant)
		}
		st.mu.Lock()
		st.grants[q.Name] = g
		st.mu.Unlock()
		how = grantText(g.Grant)
	}
	s.secretGive(q.ID, e, checked, "allowed "+how+" by the user ("+a.By+")", who, false)
}

// cooldown refuses name without asking for SecretCooldown.
func (s *server) cooldown(name string) {
	s.sec.mu.Lock()
	s.sec.cool[name] = s.now().Add(SecretCooldown)
	s.sec.mu.Unlock()
}

// secretGive reads e (it must still be checked's file), puts it into the
// machine for request id and says so; how is for the log. notice: tell
// the user of the read (one under a grant), unless notices are off. One
// read of a name at a time: under a grant several requests would else
// each run the command, or each ask to unlock.
func (s *server) secretGive(id string, e secret.Entry, checked secret.Checked, how, who string, notice bool) {
	sc, st := s.c.Secret, s.sec
	st.mu.Lock()
	if st.busy[e.Name] {
		st.mu.Unlock()
		s.log.requestf("secret request %s: %s%s: busy, it is being read for another request", id, e.Name, who)
		s.reply(SecretNo(id, SecretBusy, "another request for "+e.Name+" is being read: ask again in a moment"))
		return
	}
	st.busy[e.Name] = true
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		delete(st.busy, e.Name)
		st.mu.Unlock()
	}()
	if e.Kind() != secret.KindFile {
		// A manager may ask to unlock first: the machine waits longer.
		s.reply(SecretReading(id))
	}
	b, err := sc.Read(s.fwdCtx, e, checked)
	if err != nil {
		s.refused(id, e.Name, who, how+", but", err)
		return
	}
	defer clear(b) // best effort: the content leaves no copy here
	if err := s.secretPut(id, b); err != nil {
		s.log.requestf("secret request %s: %s%s: %s, but putting it into the machine failed: %v", id, e.Name, who, how, err)
		s.reply(SecretNo(id, SecretError, "the host could not hand it over (the bridge log there says why)"))
		return
	}
	s.log.requestf("secret request %s: %s%s: %s: %d bytes given", id, e.Name, who, how, len(b))
	s.reply(SecretGiven(id))
	if notice && s.c.Notice != nil {
		if s.c.NotifyOn != nil {
			if on, err := s.c.NotifyOn(); err != nil || !on {
				return
			}
		}
		s.c.Notice(NoticeTitle(s.c.Name, ""), "read "+e.Name+" ("+strings.TrimPrefix(how, "under the grant ")+")")
	}
}

// refused answers request id for name with refused, for err: the log
// gets err (after what: "allowed once by the user, but"), the machine
// its text, or only secret.MachineText for a secret.HostError (a
// manager's words, vaults, accounts stay on the host).
func (s *server) refused(id, name, who, what string, err error) {
	if what != "" {
		what = " " + what
	}
	s.log.requestf("secret request %s: %s%s:%s %v (refused)", id, name, who, what, err)
	text := err.Error()
	if _, ok := errors.AsType[*secret.HostError](err); ok {
		text = secret.MachineText
	}
	s.reply(SecretNo(id, SecretRefused, ForMachine(text)))
}

// secretPut runs SecretConfig.Put with b on its stdin.
func (s *server) secretPut(id string, b []byte) error {
	if s.c.Secret.Put == nil {
		return errors.New("no way into the machine")
	}
	ctx, cancel := context.WithTimeout(s.fwdCtx, secretPutWait)
	defer cancel()
	argv := s.c.Secret.Put(id)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = bytes.NewReader(b)
	cmd.Stderr = &stderrLog{log: s.log, left: stderrMax}
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("took longer than %s", secretPutWait)
		}
		return err
	}
	return nil
}

// SecretState is what a bridge tells of its secrets (the host socket).
type SecretState struct {
	Machine string     `json:"machine"`
	Pending []Question `json:"pending"`
	Grants  []Grant    `json:"grants"`
}

// secretState is the questions open (newest first) and the grants that
// hold now.
func (s *server) secretState() SecretState {
	st := s.sec
	now := s.now()
	st.mu.Lock()
	defer st.mu.Unlock()
	out := SecretState{Machine: s.c.Name, Pending: []Question{}, Grants: []Grant{}}
	for _, p := range st.open {
		out.Pending = append(out.Pending, p.q)
	}
	slices.SortFunc(out.Pending, func(a, b Question) int { return b.Asked.Compare(a.Asked) })
	for _, g := range st.grants {
		if g.Stop || now.Before(g.Until) {
			out.Grants = append(out.Grants, g.Grant)
		}
	}
	slices.SortFunc(out.Grants, func(a, b Grant) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// ErrAnswered: the question is not open (any more).
var ErrAnswered = errors.New("that request is not open any more: answered, withdrawn or timed out")

// secretAnswer answers the open question of request id for name.
func (s *server) secretAnswer(id, name string, c Choice) error {
	switch c {
	case ChoiceOnce, Choice10m, ChoiceStop, ChoiceDeny:
	default:
		return fmt.Errorf("no such answer %q", c)
	}
	st := s.sec
	st.mu.Lock()
	p := st.open[name]
	st.mu.Unlock()
	if p == nil || p.q.ID != id {
		return ErrAnswered
	}
	if !p.decide(SecretAnswer{Choice: c, By: WayPending}) {
		return ErrAnswered
	}
	return nil
}

// secretForget ends the grants and the refusal of name (its entry
// changed or went: vmchamp secret add, rm).
func (s *server) secretForget(name string) {
	st := s.sec
	st.mu.Lock()
	delete(st.grants, name)
	delete(st.cool, name)
	st.mu.Unlock()
}

// AskText is the title and body of q's question, plain text.
func AskText(q Question) (title, body string) {
	title = "vmchamp · " + q.Machine + " asks for " + q.Name
	var b strings.Builder
	b.WriteString("Machine " + q.Machine)
	if q.Project != "" {
		b.WriteString(" (project " + q.Project + ")")
	}
	if q.Network != "" {
		b.WriteString(", network " + q.Network)
	}
	b.WriteString("\n" + q.Name)
	if q.Comment != "" {
		b.WriteString(": " + q.Comment)
	}
	if q.Path != "" {
		b.WriteString("\nFile: " + q.Path)
	} else {
		b.WriteString("\nFrom: " + q.From)
	}
	if q.Claim != "" {
		b.WriteString("\nAsked by (the machine says): " + q.Claim)
	}
	return title, b.String()
}
