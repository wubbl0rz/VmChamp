package plan

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// The greeting's logo of the day: by the login's date (the machine's local
// time), the same on every machine that day. A weekday's logo, unless a
// special day's or Advent's wins. The tables below are the one place of the
// choice: greetLogoPick turns them into the login script's sh, greetLogo
// is the same choice in Go (the tests hold the two together).

// greetLogos are the logos, 4 lines each (a gradient step per line, as
// the cup), by name: the name is its files' in FastfetchDir.
var greetLogos = map[string][]string{
	"coffee":    {" ) ) )", "┌───┐╮", "│   │╯", "└───┘"},
	"medal":     {" ╲ ╱", "╭─┴─╮", "│ 1 │", "╰───╯"},
	"podium":    {"   ┌─┐", " ┌─┤1├─┐", " │2│ │3│", "═╧═╧═╧═╧═"},
	"terminal":  {"┌──────┐", "│ >_   │", "│      │", "└──────┘"},
	"cup":       ui.Cup,
	"cat":       {"       zZ", " /\\_/\\", "( -.- )", " > ^ <"},
	"catbox":    {" /\\_/\\", "( o.o )", "┌┴───┴┐", "└─────┘"},
	"tree":      {"   ★", "  ╱•╲", " ╱• •╲", "╱•_┃_•╲"},
	"cake":      {" ╷ ╷ ╷", "┌┴─┴─┴┐", "│~~~~~│", "└─────┘"},
	"gift":      {" ╲ ╱", "┌─┼─┐", "│ │ │", "└─┴─┘"},
	"fireworks": {"✦  ╲ │ ╱", "   ─ ✦ ─", "   ╱ │ ╲  ✦", "✦"},
	"heart":     {"▄█▄ ▄█▄", "███████", " ▀███▀", "   ▀"},
	"ghost":     {" ▄███▄", "██▀█▀██", "███████", "█▀█▀█▀█"},
}

// greetWeekdays are the weekdays' logos, Monday first (date's %u - 1).
var greetWeekdays = [7]string{"coffee", "medal", "podium", "terminal", "cup", "cat", "catbox"}

// greetDays are the special days' logos by month and day (MMDD); they win
// over Advent and the weekday. 06.12.: the first beta's birthday.
var greetDays = map[string]string{
	"1206": "cake",
	"1224": "gift", "1225": "gift", "1226": "gift",
	"1231": "fireworks", "0101": "fireworks",
	"0214": "heart",
	"1031": "ghost",
}

// greetAdvent is Advent's logo: from the first Advent Sunday (the fourth
// Sunday before 25.12., between 27.11. and 03.12.) to 23.12.
const greetAdvent = "tree"

// greetLogo is the logo of day t (greetLogoPick's choice).
func greetLogo(t time.Time) string {
	if l, ok := greetDays[t.Format("0102")]; ok {
		return l
	}
	// k: days since 27.11.; Advent from the Sunday on or after it.
	k := t.YearDay() - time.Date(t.Year(), 11, 27, 0, 0, 0, 0, time.UTC).YearDay()
	if k >= int(t.Weekday()) && k <= 26 {
		return greetAdvent
	}
	return greetWeekdays[(int(t.Weekday())+6)%7]
}

// greetLogoPick is sh (POSIX) that sets v to the logo of the day: date's
// fields read into __vmchamp_[uwmd] (weekday 1-7 and 0-6, month, day),
// then greetLogo's choice.
func greetLogoPick(v string) string {
	days := map[string][]string{}
	for d, l := range greetDays {
		days[l] = append(days[l], d)
	}
	var cases []string
	for l, ds := range days {
		sort.Strings(ds)
		cases = append(cases, `  `+strings.Join(ds, " | ")+`) `+v+`=`+l+` ;;`)
	}
	sort.Strings(cases)
	var week []string
	for i, l := range greetWeekdays {
		week = append(week, fmt.Sprintf("%d) %s=%s ;;", i+1, v, l))
	}
	// One date: no midnight between its fields. No here-document: the
	// login script indents this.
	return `__vmchamp_x=$(date '+%u %w %m %d')
__vmchamp_u=${__vmchamp_x%% *} __vmchamp_x=${__vmchamp_x#* }
__vmchamp_w=${__vmchamp_x%% *} __vmchamp_x=${__vmchamp_x#* }
__vmchamp_m=${__vmchamp_x%% *} __vmchamp_d=${__vmchamp_x#* }
case $__vmchamp_m$__vmchamp_d in
` + strings.Join(cases, "\n") + `
  *)
    case $__vmchamp_m in
      11) __vmchamp_k=$((${__vmchamp_d#0} - 27)) ;;
      12) __vmchamp_k=$((${__vmchamp_d#0} + 3)) ;;
      *) __vmchamp_k=-1 ;;
    esac
    if [ "$__vmchamp_k" -ge "$__vmchamp_w" ] && [ "$__vmchamp_k" -le 26 ]; then
      ` + v + `=` + greetAdvent + `
    else
      case $__vmchamp_u in ` + strings.Join(week, " ") + ` esac
    fi ;;
esac
unset __vmchamp_x __vmchamp_u __vmchamp_w __vmchamp_m __vmchamp_d __vmchamp_k`
}
