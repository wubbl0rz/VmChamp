package sshagent

import (
	"crypto/rand"
	"math/big"
	"strings"
	"sync"
)

// words are the code words of a question (Codes): 256 short, plain
// English words, none a prefix of another and none easy to mistake for
// another when typed; two make a code (65536 codes).
var words = strings.Fields(`
able acid aged army baby back bake ball band bank barn bath beam bean bear
bell belt bike bird blue boat body bold bone book boot bowl brick bush
cake calm camp card cart cave chalk chef chip city clay cloud coal coat
code coin cold cook cork corn crab crow cube cup dark dawn deer desk dice
dish dock door dove drum duck dust eagle earth echo edge egg fair
farm fern film fire fish flag flute foam fog fork fox frog fruit gate gift
glass glow goat gold golf grape grass gull hall hand harp hawk heart hill
hive honey hook horn horse house ink iron jade jam jar jazz jelly
jet juice kelp kettle key kite kiwi knee knot lake lamb lamp leaf
lemon lily lime lion lock log loud mango maple mask meal melon
milk mint mole moon moss moth mouse mud mug nail navy nest net noon north
nut oak oat ocean olive onion otter owl palm panda paper park
pearl pen pepper piano pig pine pink pipe plum pond pony pool pot puppy
quail quiet quilt rabbit radio rain raven reef rice ring river road robin
rock roof rope rose ruby rug sail salt sand scarf seal sheep shell ship
shoe silk silver sky sled slow smile snail snow soap sock sofa soup spoon
star steam stone storm sugar sun swan table tent tiger toast tooth torch
tower toy train tree tulip turtle twig van vase violet wagon wall whale
wheat wind wolf wood wool yard yarn zebra bloom tiny
`)

// codeWords is how many words a code has.
const codeWords = 2

// MaxTries is how often a code may be typed wrong before the question is
// denied (one typo is fine; guessing gets two of 65536).
const MaxTries = 2

// NewCode is a random code: codeWords words joined by "-".
func NewCode() string {
	ws := make([]string, codeWords)
	for i := range ws {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(words))))
		if err != nil {
			panic(err) // crypto/rand does not fail on Linux
		}
		ws[i] = words[n.Int64()]
	}
	return strings.Join(ws, "-")
}

// NormCode is a typed code as NewCode has it: lower case, words joined
// by "-" whether typed with spaces, "-" or "_".
func NormCode(s string) string {
	f := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return r == ' ' || r == '-' || r == '_' || r == '\t' })
	return strings.Join(f, "-")
}

// Codes is the open question of one machine that a code typed in the
// machine (vmchamp-confirm) answers: at most one at a time.
type Codes struct {
	// Guard counts the wrong codes and refuses all codes in a lockout:
	// the one of the machine's Proxy (nil: one of its own, in memory).
	Guard *Guard

	mu  sync.Mutex
	cur *pending
}

// guard is c.Guard, made if nil. With c.mu held.
func (c *Codes) guard() *Guard {
	if c.Guard == nil {
		c.Guard = &Guard{}
	}
	return c.Guard
}

type pending struct {
	code  string
	tries int
	left  bool        // its asker left (Left): an answer is for the next try
	done  chan Answer // gets one answer, buffered
}

// replaced is what a question's channel gets when a newer one took its
// place (only one whose asker left can still be open then).
const replaced Answer = -1

// Open makes code the open question's; its answer comes on the channel
// (Allow for the code, Deny after MaxTries wrong ones). The func ends the
// question.
func (c *Codes) Open(code string) (<-chan Answer, func()) {
	p := &pending{code: code, done: make(chan Answer, 1)}
	c.mu.Lock()
	if c.cur != nil {
		c.cur.done <- replaced
	}
	c.cur = p
	c.mu.Unlock()
	return p.done, func() {
		c.mu.Lock()
		if c.cur == p {
			c.cur = nil
		}
		c.mu.Unlock()
	}
}

// Left marks the open question of code as one whose asker left: Try
// answers its code with CodeOKLater.
func (c *Codes) Left(code string) {
	c.mu.Lock()
	if c.cur != nil && c.cur.code == code {
		c.cur.left = true
	}
	c.mu.Unlock()
}

// The results of Try.
const (
	CodeOK      = "ok"
	CodeOKLater = "ok-later"
	CodeOKFor   = "ok-10m"
	CodeWrong   = "wrong"
	CodeNone    = "none"
	CodeDenied  = "denied"
)

// Try answers the open question with typed: CodeOK (allowed),
// CodeOKLater (allowed, but its asker left: for the next try), CodeOKFor
// (ForWindow, then the code: allowed for AllowWindow), CodeWrong (tries
// left), CodeDenied (the last try was wrong: denied) or CodeNone (no
// question is open). In a lockout (Guard) it is CodeDenied whatever is
// typed, the right code too: nothing is compared.
func (c *Codes) Try(typed string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	g := c.guard()
	if g.Locked() {
		return CodeDenied
	}
	p := c.cur
	if p == nil {
		return CodeNone
	}
	code, window := strings.CutPrefix(NormCode(typed), ForWindow+"-")
	if code == p.code {
		c.cur = nil
		if window {
			p.done <- AllowFor
			return CodeOKFor
		}
		p.done <- Allow
		if p.left {
			return CodeOKLater
		}
		return CodeOK
	}
	p.tries++
	// A wrong code that starts a lockout ends the question too.
	if g.wrongCode() || p.tries >= MaxTries {
		c.cur = nil
		p.done <- Deny
		return CodeDenied
	}
	return CodeWrong
}
