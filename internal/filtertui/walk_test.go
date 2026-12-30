package filtertui

import (
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/wubbl0rz/VmChamp/internal/asks"
	"github.com/wubbl0rz/VmChamp/internal/blocks"
	"github.com/wubbl0rz/VmChamp/internal/egress"
)

// A random walk over the whole view (rules, blocked, groups, entries,
// popups) must never panic, in Update nor View. The keys are a fixed
// alphabet; a walk is replayed from its seed. VMCHAMP_WALK=N runs N
// walks (default a few hundred, quick); VMCHAMP_WALK_SEED=S starts at
// seed S (alone: replays it).

// walkKeys are the keys a walk picks from: named keys, the letters the
// view knows, and text that goes into an entry or a rule.
var walkKeys = []string{
	"up", "down", "pgup", "pgdown", "home", "end", "tab", "shift+tab", "enter", "esc",
	"left", "right", "backspace", "delete", "shift+up", "shift+down", "ctrl+s", "ctrl+c",
	"a", "e", "n", "c", "d", "x", "t", "@", "/", "L", "y", "r", "q", "u", "s", "o",
	"i", "1", " ", ":", "#", "-", ".", "ü", "日", "🙂", "*",
	"include ", "exclude ", "10.0.0.0/8", "example.org", "@mirrors", "@https", "443",
	"allow ", "deny ", "name/https ", "ip/tcp ",
}

// walkMsg is a message besides keys: sizes (tiny ones too), the
// clock, new blocks.
func walkMsg(r *rand.Rand) tea.Msg {
	switch r.IntN(4) {
	case 0:
		sizes := [][2]int{{160, 40}, {80, 24}, {40, 10}, {20, 5}, {1, 1}, {0, 0}, {200, 8}, {60, 60}}
		s := sizes[r.IntN(len(sizes))]
		return tea.WindowSizeMsg{Width: s[0], Height: s[1]}
	case 1:
		return tickMsg(now)
	default:
		return BlocksChanged{}
	}
}

// walkEnv is one of a few starting points: files with and without
// groups, blocks and an ask.
func walkEnv(r *rand.Rand) *fakeEnv {
	e := &fakeEnv{}
	switch r.IntN(3) {
	case 0:
		e.file = []byte(sample + "allow name/https @mirrors:@https\nallow ip/tcp @office:@ssh\n")
	case 1:
		e.file = nil
	default:
		e.file = []byte("allow ip/tcp @npm:443\n")
	}
	switch r.IntN(4) {
	case 0:
		e.global = []byte(officeFile + "\ngroup @Ünï\n  include ünïcode.example\ngroup @empty\n\ngroup @https\n  include 8443\n")
	case 1:
		e.global = nil
	case 2:
		e.global = []byte("group @ports\n  include 22\n  include 2222\n  exclude 2223\n")
	default:
		e.global = []byte(globalFile)
	}
	e.users = map[string][]string{"@mirrors": {"a", "myproj"}, "@npm": {"b"}}
	if r.IntN(2) == 0 {
		pypi := "allow name/https @pypi:@https"
		e.blks = []blocks.Target{
			{Target: "files.pythonhosted.org:443", Count: 12, Last: now.Add(-2 * time.Minute), Allow: "allow name/https files.pythonhosted.org:@https", Group: "@pypi", GroupAllow: pypi},
			{Target: "ünï.example.com:443", Count: 3, Last: now.Add(-3 * time.Minute), Allow: "allow name/https ünï.example.com:@https"},
			{Target: "10.1.2.3:5432", Count: 1, Last: now.Add(-time.Minute), Allow: "allow ip/tcp 10.1.2.3/32:5432"},
		}
	}
	if r.IntN(3) == 0 {
		e.ask = &asks.Ask{Rule: "allow name/https pypi.org:@https", Why: "pip", Asked: now, State: asks.Open}
	}
	return e
}

// walkFixed are vmchamp's groups and, sometimes, a feature's.
func walkFixed(r *rand.Rand) []egress.GroupSource {
	fs := []egress.GroupSource{egress.Shipped(nil, "")}
	if r.IntN(2) == 0 {
		gs, _ := egress.ParseGroups([]byte("group @docker-hub\n  include registry-1.docker.io\n  include *.docker.com\n"), "feature docker")
		fs = append(fs, egress.StaticSource(gs...))
	}
	return fs
}

// walkStep is a message of a walk and how it reads in a test.
type walkStep struct {
	msg  tea.Msg
	text string
}

// walkSetup is the start of the walk seed: its files and config, and
// the random source its steps come from.
func walkSetup(seed uint64) (*fakeEnv, Config, *rand.Rand) {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	env := walkEnv(r)
	cfg := Config{Name: "myproj", Mode: "filtered", Running: true, Template: "# template\n", GlobalHead: "# head\n",
		Fixed: walkFixed(r), Groups: r.IntN(2) == 0, Global: r.IntN(4) == 0, Focus: Pane(r.IntN(2)), Now: func() time.Time { return now }}
	return env, cfg, r
}

// walkSteps are n random steps.
func walkSteps(r *rand.Rand, n int) []walkStep {
	var out []walkStep
	for range n {
		if r.IntN(25) == 0 {
			msg := walkMsg(r)
			out = append(out, walkStep{msg, fmt.Sprintf("%#v", msg)})
			continue
		}
		k := walkKeys[r.IntN(len(walkKeys))]
		out = append(out, walkStep{walkKey(k), strconv.Quote(k)})
	}
	return out
}

// replay runs the steps on a model of seed's start: the panic and the
// place it came from ("" none).
func replay(seed uint64, steps []walkStep) (failure, where string) {
	env, cfg, _ := walkSetup(seed)
	defer func() {
		if p := recover(); p != nil {
			stack := string(debug.Stack())
			failure = fmt.Sprintf("%v\n%s", p, stack)
			where = fmt.Sprint(p)
			for _, l := range strings.Split(stack, "\n") {
				if strings.Contains(l, "/filtertui/") && !strings.Contains(l, "_test.go") {
					where += " " + strings.TrimSpace(strings.Split(l, " +")[0])
					break
				}
			}
		}
	}()
	m, err := New(cfg, env)
	if err != nil {
		return "", ""
	}
	var mm tea.Model = m
	mm, _ = mm.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	for _, s := range steps {
		mm, _ = mm.Update(s.msg)
		_ = mm.View()
	}
	return "", ""
}

// shrink drops steps while the same panic stays.
func shrink(seed uint64, steps []walkStep, where string) []walkStep {
	for changed := true; changed; {
		changed = false
		for i := 0; i < len(steps); i++ {
			try := append(append([]walkStep{}, steps[:i]...), steps[i+1:]...)
			if _, w := replay(seed, try); w == where {
				steps, changed = try, true
				i--
			}
		}
	}
	return steps
}

// FuzzKeys is the walk led by coverage (go test -fuzz FuzzKeys): the
// first byte picks the start, each other byte a key (or, past the keys,
// a message). Found inputs belong in a test of their own, not in
// testdata.
func FuzzKeys(f *testing.F) {
	f.Add([]byte{65, 0, 1, 2})
	f.Add([]byte{3, 27, 8, 19, 22})
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) == 0 || len(b) > 400 {
			return
		}
		seed := uint64(b[0])
		_, _, r := walkSetup(seed)
		var steps []walkStep
		for _, c := range b[1:] {
			if int(c) < len(walkKeys) {
				steps = append(steps, walkStep{walkKey(walkKeys[c]), strconv.Quote(walkKeys[c])})
			} else if c%8 == 0 {
				msg := walkMsg(r)
				steps = append(steps, walkStep{msg, fmt.Sprintf("%#v", msg)})
			}
		}
		if fail, _ := replay(seed, steps); fail != "" {
			var keys []string
			for _, s := range steps {
				keys = append(keys, s.text)
			}
			t.Fatalf("seed %d, steps %s:\n%s", seed, strings.Join(keys, ", "), fail)
		}
	})
}

// walkKey is keyMsg with the keys it does not name.
func walkKey(k string) tea.KeyMsg {
	named := map[string]tea.KeyType{"shift+tab": tea.KeyShiftTab, "left": tea.KeyLeft, "right": tea.KeyRight, "delete": tea.KeyDelete}
	if t, ok := named[k]; ok {
		return tea.KeyMsg{Type: t}
	}
	return keyMsg(k)
}

func TestWalk(t *testing.T) {
	walks, n := 300, 200
	if s := os.Getenv("VMCHAMP_WALK"); s != "" {
		walks, _ = strconv.Atoi(s)
	}
	first := uint64(1)
	if s := os.Getenv("VMCHAMP_WALK_SEED"); s != "" {
		first, _ = strconv.ParseUint(s, 10, 64)
		if os.Getenv("VMCHAMP_WALK") == "" {
			walks = 1
		}
	}
	// The walks share nothing: one per CPU at a time.
	wheres := make([]string, walks)
	var next atomic.Int64
	var wg sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for i := next.Add(1) - 1; i < int64(walks); i = next.Add(1) - 1 {
				seed := first + uint64(i)
				_, _, r := walkSetup(seed)
				_, wheres[i] = replay(seed, walkSteps(r, n))
			}
		})
	}
	wg.Wait()
	seen := map[string]bool{}
	for i, where := range wheres {
		if where == "" || seen[where] {
			continue
		}
		seed := first + uint64(i)
		_, _, r := walkSetup(seed)
		steps := walkSteps(r, n)
		seen[where] = true
		steps = shrink(seed, steps, where)
		fail, _ := replay(seed, steps)
		var keys []string
		for _, s := range steps {
			keys = append(keys, s.text)
		}
		env, cfg, _ := walkSetup(seed)
		t.Errorf("seed %d: %s\nsetup: rules %q global %q blocks %d ask %v groups %v global %v focus %d fixed %d\nsteps: %s\n%s",
			seed, where, env.file, env.global, len(env.blks), env.ask != nil, cfg.Groups, cfg.Global, cfg.Focus, len(cfg.Fixed), strings.Join(keys, ", "), fail)
	}
}
