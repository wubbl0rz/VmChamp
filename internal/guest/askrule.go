package guest

// vmchamp-info filter ask: an agent in the machine asks the user for a
// network rule (askrule). The host checks it (only narrow rules: names
// and groups of names), records it and tells the user; the user decides
// in vmchamp filter on the host. Nothing here changes a rule.

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The states of an ask (NetAsk.State): as the host's record has them,
// and Refused for one the host did not take.
const (
	AskOpen    = "open"
	AskAllowed = "allowed"
	AskDenied  = "denied"
	AskRefused = "refused"
)

// NetAsk is an ask and what became of it.
type NetAsk struct {
	Rule      string    `json:"rule"`  // as the host reads it
	State     string    `json:"state"` // AskOpen, AskAllowed, AskDenied, AskRefused
	Why       string    `json:"why,omitempty"`
	Asked     time.Time `json:"asked,omitzero"`
	Decided   time.Time `json:"decided,omitzero"`
	UntilStop bool      `json:"until_stop,omitempty"` // allowed until the machine stops
	// Reason says why the host refused it, or why it is allowed already.
	Reason string `json:"reason,omitempty"`
	// New: this request made the ask; Notice is the way the user was
	// told (bridge.NoticeDBus, ...; "" when not).
	New    bool   `json:"new,omitempty"`
	Notice string `json:"notice,omitempty"`
	// Retry: a denied rule may be asked again from then.
	Retry time.Time `json:"retry,omitzero"`
}

// NetAsks are the asks of lately (filter ask --status), oldest first.
type NetAsks struct {
	Network string   `json:"network,omitempty"`
	Asks    []NetAsk `json:"asks"`
}

// The waits of filter ask --wait: its default, the time between two
// looks.
var askWaitDefault, askPoll = 10 * time.Minute, 2 * time.Second

// FilterAskUsage is vmchamp-info filter ask's usage.
const FilterAskUsage = `usage: vmchamp-info filter ask <rule> --why <text> [--wait [d]] [--json]
       vmchamp-info filter ask --status [--json]
Ask the user for a network rule (network mode filtered). The user decides
on the host in vmchamp filter: allow until the machine stops, allow
always, or deny. Only narrow rules: names and groups of names, as
vmchamp-info filter test offers them; never *, a network or a group such
as @internet. One ask at a time; a denied rule not again for an hour.
  --why <text>   why the machine needs it; the user sees it, marked as
                 from the agent
  --wait [d]     wait for the answer (default 10m): exit 0 allowed,
                 1 denied, 3 no answer yet
  --status       the asks of lately and what became of them
Exit codes: 0 asked or allowed, 1 refused or denied, 2 no answer from
the host or misuse, 3 still open after --wait.`

// infoFilterAsk is vmchamp-info filter ask; args are those after "ask".
func infoFilterAsk(w, ew io.Writer, args []string) int {
	var words []string
	why, hasWhy, wait, status, asJSON := "", false, time.Duration(0), false, false
	usage := func(msg string) int {
		fmt.Fprintf(ew, "error: %s\n  vmchamp-info filter ask --help\n", msg)
		return 2
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-h" || a == "--help":
			fmt.Fprintln(w, FilterAskUsage)
			return 0
		case a == "--json":
			asJSON = true
		case a == "--status":
			status = true
		case a == "--why":
			if i+1 >= len(args) {
				return usage("--why wants a text")
			}
			why, hasWhy = args[i+1], true
			i++
		case strings.HasPrefix(a, "--why="):
			why, hasWhy = strings.TrimPrefix(a, "--why="), true
		case a == "--wait":
			wait = askWaitDefault
			if i+1 < len(args) {
				if d, err := time.ParseDuration(args[i+1]); err == nil {
					wait = d
					i++
				}
			}
			if wait <= 0 {
				return usage("--wait: a duration above 0, as 10m")
			}
		case strings.HasPrefix(a, "--wait="):
			d, err := time.ParseDuration(strings.TrimPrefix(a, "--wait="))
			if err != nil || d <= 0 {
				return usage("--wait: a duration above 0, as 10m")
			}
			wait = d
		case strings.HasPrefix(a, "-"):
			return usage("unknown option " + a)
		default:
			words = append(words, a)
		}
	}
	enc := func(v any) int {
		e := json.NewEncoder(w)
		e.SetIndent("", "  ")
		if err := e.Encode(v); err != nil {
			fmt.Fprintf(ew, "error: %v\n", err)
			return 2
		}
		return 0
	}
	fail := func(err error) int {
		fmt.Fprintf(ew, "error: %v\n", err)
		return 2
	}
	if status {
		if len(words) > 0 || hasWhy || wait != 0 {
			return usage("--status takes nothing else but --json")
		}
		var as NetAsks
		if err := askNet(bridge.NetAsked, "", "", &as); err != nil {
			return fail(err)
		}
		if asJSON {
			return enc(&as)
		}
		writeNetAsks(w, &as, now())
		return 0
	}
	rule := strings.Join(words, " ")
	switch {
	case rule == "":
		return usage(`which rule? As in: vmchamp-info filter ask "allow name/https pypi.org:@https" --why "pip install"`)
	case !hasWhy || strings.TrimSpace(why) == "":
		return usage("--why: say why the machine needs it; the user sees it")
	case len(why) > bridge.MaxAskWhyIn:
		return usage(fmt.Sprintf("--why: at most %d bytes", bridge.MaxAskWhyIn))
	}
	if err := bridge.CheckRule(rule); err != nil {
		return fail(err)
	}
	var a NetAsk
	if err := askNet(bridge.NetAsk, rule, why, &a); err != nil {
		return fail(err)
	}
	if !asJSON {
		writeNetAsk(w, &a)
	}
	if wait > 0 && a.State == AskOpen {
		a = waitAsk(w, a, wait, asJSON)
	}
	code := askCode(a.State)
	if asJSON {
		if c := enc(&a); c != 0 {
			return c
		}
	}
	return code
}

// askCode is the exit code of an ask in state.
func askCode(state string) int {
	switch state {
	case AskRefused, AskDenied:
		return 1
	case "waiting":
		return 3
	}
	return 0
}

// waitAsk looks at a every askPoll until the user decided or wait is
// over; open then exits 3. Errors while it waits (the bridge
// reconnecting) only count at the end.
func waitAsk(w io.Writer, a NetAsk, wait time.Duration, quiet bool) NetAsk {
	if !quiet {
		fmt.Fprintf(w, "waiting for the user's answer, up to %s\n", wait)
	}
	end := now().Add(wait)
	for now().Before(end) {
		sleep(askPoll)
		var as NetAsks
		if askNet(bridge.NetAsked, "", "", &as) != nil {
			continue
		}
		for i := len(as.Asks) - 1; i >= 0; i-- {
			if as.Asks[i].Rule == a.Rule && as.Asks[i].Asked.Equal(a.Asked) {
				if as.Asks[i].State != AskOpen {
					b := as.Asks[i]
					if !quiet {
						writeAskOutcome(w, &b)
					}
					return b
				}
				break
			}
		}
	}
	if !quiet {
		fmt.Fprintln(w, "no answer yet; the ask stays open: vmchamp-info filter ask --status")
	}
	a.State = "waiting"
	return a
}

// sleep is time.Sleep; a var for tests.
var sleep = time.Sleep

// writeNetAsk writes the host's answer to an ask.
func writeNetAsk(w io.Writer, a *NetAsk) {
	var b strings.Builder
	switch a.State {
	case AskRefused:
		fmt.Fprintf(&b, "not asked: %s\n", a.Reason)
		if !a.Retry.IsZero() {
			fmt.Fprintf(&b, "  may be asked again at %s\n", a.Retry.Local().Format("15:04"))
		}
	case AskOpen:
		if a.New {
			fmt.Fprintf(&b, "asked the user for: %s\n", a.Rule)
		} else {
			fmt.Fprintf(&b, "already asked, still open: %s\n", a.Rule)
		}
		fmt.Fprintf(&b, "  the user decides on the host (vmchamp filter)%s\n", noticeWords(a.Notice))
		b.WriteString("  what became of it: vmchamp-info filter ask --status\n")
	default:
		writeAskOutcome(&b, a)
	}
	io.WriteString(w, b.String())
}

// noticeWords says how the user was told of a new ask.
func noticeWords(way string) string {
	switch {
	case way == bridge.NoticeDBus || strings.HasPrefix(way, bridge.NoticePty):
		return "; a notice went to them"
	case way == bridge.NoticeOff:
		return "; notices are off for this machine (setting notify), so they see it only there"
	}
	return ""
}

// writeAskOutcome writes a decided ask.
func writeAskOutcome(w io.Writer, a *NetAsk) {
	switch {
	case a.State == AskAllowed && a.Reason != "":
		fmt.Fprintf(w, "allowed already (%s): %s\n", a.Reason, a.Rule)
	case a.State == AskAllowed && a.UntilStop:
		fmt.Fprintf(w, "allowed until the machine stops: %s\n", a.Rule)
	case a.State == AskAllowed:
		fmt.Fprintf(w, "allowed: %s\n", a.Rule)
	case a.State == AskDenied:
		fmt.Fprintf(w, "denied: %s\n", a.Rule)
	}
}

// writeNetAsks writes filter ask --status.
func writeNetAsks(w io.Writer, as *NetAsks, at time.Time) {
	var b strings.Builder
	b.WriteString("asks for network rules · the user decides on the host (vmchamp filter)\n")
	if len(as.Asks) == 0 {
		b.WriteString("  none lately\n")
	}
	var rows [][]string
	for _, a := range as.Asks {
		state := a.State
		switch {
		case a.State == AskAllowed && a.UntilStop:
			state = "allowed until stop"
		case a.State == AskDenied:
			if !a.Retry.IsZero() && a.Retry.After(at) {
				state += ", not again before " + a.Retry.Local().Format("15:04")
			}
		}
		rows = append(rows, []string{a.Rule, state, ui.AgoAt(a.Asked, at)})
	}
	if len(rows) > 0 {
		ui.Table(&b, []string{"rule", "state", "asked"}, rows)
	}
	writeNetWarnings(&b, nil, as.Network)
	io.WriteString(w, b.String())
}
