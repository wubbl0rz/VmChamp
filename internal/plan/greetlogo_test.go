package plan

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 12, 0, 0, 0, time.UTC) }

// firstAdvent is the first Advent Sunday of year y: the fourth Sunday
// before 25.12., counted afresh here.
func firstAdvent(y int) time.Time {
	t := day(y, 12, 24)
	for t.Weekday() != time.Sunday {
		t = t.AddDate(0, 0, -1)
	}
	return t.AddDate(0, 0, -21)
}

// wantLogo is the logo of day t by the rules as the user gave them.
func wantLogo(t time.Time) string {
	md := t.Format("01-02")
	switch {
	case md == "12-06":
		return "cake"
	case md >= "12-24" && md <= "12-26":
		return "gift"
	case md == "12-31" || md == "01-01":
		return "fireworks"
	case md == "02-14":
		return "heart"
	case md == "10-31":
		return "ghost"
	case t.Weekday() == time.Sunday && !t.Before(firstAdvent(t.Year())) && md <= "12-23":
		return "tree"
	}
	return map[time.Weekday]string{time.Monday: "coffee", time.Tuesday: "medal", time.Wednesday: "podium",
		time.Thursday: "terminal", time.Friday: "cup", time.Saturday: "cat", time.Sunday: "catbox"}[t.Weekday()]
}

// The logo of the day: each weekday, each special day, the Advent
// Sundays (06.12. on one: the cake), the year's turn.
func TestGreetLogo(t *testing.T) {
	for _, c := range []struct {
		t    time.Time
		want string
	}{
		{day(2027, 1, 4), "coffee"}, {day(2027, 1, 5), "medal"}, {day(2027, 1, 6), "podium"},
		{day(2027, 1, 7), "terminal"}, {day(2027, 1, 8), "cup"}, {day(2027, 1, 9), "cat"},
		{day(2027, 1, 10), "catbox"},
		// The year's turn.
		{day(2026, 12, 30), "podium"}, {day(2026, 12, 31), "fireworks"}, {day(2027, 1, 1), "fireworks"},
		{day(2027, 1, 2), "cat"},
		// The Advent Sundays only: 2026 from 29.11., 2028 from 03.12.,
		// 2022 from 27.11.; the days between are their weekday's.
		{day(2026, 11, 28), "cat"}, {day(2026, 11, 29), "tree"}, {day(2026, 11, 30), "coffee"},
		{day(2026, 12, 5), "cat"}, {day(2026, 12, 6), "cake"}, {day(2026, 12, 7), "coffee"},
		{day(2026, 12, 13), "tree"}, {day(2026, 12, 20), "tree"}, {day(2026, 12, 23), "podium"},
		{day(2026, 12, 24), "gift"}, {day(2026, 12, 25), "gift"}, {day(2026, 12, 26), "gift"},
		{day(2026, 12, 27), "catbox"},
		{day(2028, 12, 2), "cat"}, {day(2028, 12, 3), "tree"}, {day(2028, 12, 6), "cake"},
		{day(2022, 11, 26), "cat"}, {day(2022, 11, 27), "tree"},
		{day(2027, 2, 14), "heart"}, {day(2027, 10, 31), "ghost"}, {day(2028, 2, 29), "medal"},
	} {
		if got := greetLogo(c.t); got != c.want || wantLogo(c.t) != c.want {
			t.Errorf("%s: %s (rules: %s), want %s", c.t.Format("Mon 2006-01-02"), got, wantLogo(c.t), c.want)
		}
	}
	for y := 2022; y <= 2034; y++ {
		if a := firstAdvent(y); a.Month() == 11 && a.Day() < 27 || a.Month() == 12 && a.Day() > 3 || a.Weekday() != time.Sunday {
			t.Errorf("first Advent %s", a)
		}
	}
	for d := day(2022, 1, 1); d.Year() < 2035; d = d.AddDate(0, 0, 1) {
		if got, want := greetLogo(d), wantLogo(d); got != want {
			t.Errorf("%s: %s, want %s", d.Format("Mon 2006-01-02"), got, want)
		}
	}
}

// The login's sh picks as greetLogo, day by day over years, in every shell
// at hand (a login shell may be any POSIX one).
func TestGreetLogoPick(t *testing.T) {
	linuxTools(t)
	var dates, want strings.Builder
	for d := day(2025, 1, 1); d.Year() < 2030; d = d.AddDate(0, 0, 1) {
		u := (int(d.Weekday())+6)%7 + 1
		dates.WriteString(fmt.Sprintf("%d %d %s\n", u, d.Weekday(), d.Format("01 02")))
		want.WriteString(fmt.Sprintf("%s %d\n", greetLogo(d), u))
	}
	// Fedora's sh is bash, whose set lists this script itself, line by line.
	script := `unset BASH_EXECUTION_STRING
date() { printf '%s\n' "$F"; }
while IFS= read -r F; do
` + greetLogoPick("l", "n") + `
echo "$l $n"
done
set | grep '^__vmchamp' || :
`
	ran := 0
	for _, sh := range []string{"sh", "bash", "dash", "busybox"} {
		args := []string{"-c", script}
		if sh == "busybox" {
			args = append([]string{"sh"}, args...)
		}
		if _, err := exec.LookPath(sh); err != nil {
			continue
		}
		cmd := exec.Command(sh, args...)
		cmd.Stdin = strings.NewReader(dates.String())
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v %s", sh, err, out)
		}
		ran++
		if got := string(out); got != want.String() {
			g, w := strings.Split(got, "\n"), strings.Split(want.String(), "\n")
			ds := strings.Split(dates.String(), "\n")
			for i := range w {
				if i >= len(g) || g[i] != w[i] {
					t.Fatalf("%s: date %q: %q, want %q", sh, ds[i], g[min(i, len(g)-1)], w[i])
				}
			}
			t.Fatalf("%s: extra output %q", sh, g[len(w):])
		}
	}
	if ran == 0 {
		t.Skip("no shell")
	}
}

// Every logo has the cup's 4 lines (a gradient step each) and fits the
// greeting's column; no $ (fastfetch's color mark) nor tab.
func TestGreetLogos(t *testing.T) {
	for _, l := range greetWeekdays {
		if greetLogos[l] == nil {
			t.Errorf("weekday logo %s missing", l)
		}
	}
	for _, l := range greetDays {
		if greetLogos[l] == nil {
			t.Errorf("day logo %s missing", l)
		}
	}
	if greetLogos[greetAdvent] == nil {
		t.Errorf("Advent's logo missing")
	}
	for name, l := range greetLogos {
		if len(l) != 4 {
			t.Errorf("%s: %d lines", name, len(l))
		}
		// The top line (steam, ribbon, a cat's zZ) does not stick out
		// beyond the body: the week's dots are centred by the widest line.
		body := 0
		for _, line := range l[1:] {
			body = max(body, len([]rune(line)))
		}
		if w := len([]rune(l[0])); w > body {
			t.Errorf("%s: top line %q is %d wide, the body %d", name, l[0], w, body)
		}
		for _, line := range l {
			if w := len([]rune(line)); w > 11 || strings.ContainsAny(line, "$\t") || strings.TrimRight(line, " ") != line {
				t.Errorf("%s: line %q (%d wide)", name, line, w)
			}
		}
	}
	if got := greetLogoFile(greetLogos["cup"]); got != "$1┌─────┐\n$2╰╮ 1 ╭╯\n$3 ╰─┬─╯\n$4  ═╧═\n" {
		t.Errorf("cup's file %q", got)
	}
}

// The week's dots: u filled, centred under the logo, in $5 and $6.
func TestGreetDotsFile(t *testing.T) {
	cup := greetLogoFile(greetLogos["cup"])
	for u, want := range map[int]string{1: "$5●$6○○○○○○\n", 3: "$5●●●$6○○○○\n", 7: "$5●●●●●●●$6\n"} {
		if got := greetDotsFile(greetLogos["cup"], u); got != cup+want {
			t.Errorf("cup, day %d: %q", u, strings.TrimPrefix(got, cup))
		}
	}
	podium := greetLogos["podium"]
	got := strings.TrimPrefix(greetDotsFile(podium, 2), greetLogoFile(podium))
	if want := "$5 ●●$6○○○○○\n"; got != want {
		t.Errorf("podium (9 wide), day 2: %q, want %q", got, want)
	}
}
