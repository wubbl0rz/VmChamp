package engine

import (
	"cmp"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/ui"
)

// Slow package mirrors. A base's build (its RUN steps, on the host's
// engine or the builder VM's) and the builder's bootstrap download
// packages; a slow mirror makes them take many minutes with nothing
// telling why. dlMeter reads the package manager's output, the lines
// vmchamp sees anyway, and measures the download rate:
//
//   - apt: "Need to get 90.0 MB of archives." and the status protocol's
//     "dlstatus:" percent (APT::Status-Fd, the bases' apt-get) give the
//     bytes so far, twice a second. Without them (apt-get update, the
//     bootstrap's apt-get -q) a "Get:N url ... [size]" line comes as a
//     file starts: the one before from that host is done then. The hosts
//     come from the Get lines' URLs. "Fetched 90.0 MB in 3min 35s
//     (420 kB/s)" ends a download.
//   - dnf (4 and 5): a line per file done, with its rate and size
//     ("1.2 MB/s | 3.4 MB  00:02", "| 1.2 MiB/s | 3.4 MiB | 00m02s"), the
//     "Total" line ends the download. No hosts.
//   - pacman: without a terminal no progress at all, only "Total Download
//     Size:" and a "downloading..." line per file: the rate is the size
//     over the time from ":: Retrieving packages..." to the next other
//     line, known at the end.
//
// The rate is measured over at least slowWindow of downloading; below
// slowRate a warning names the hosts, once per host and meter (a build,
// the bootstrap). A file's or a download's own summary (apt's Fetched,
// dnf's lines) counts too when it took slowWindow or longer.
const (
	slowRate   = 200_000          // bytes per second (200 KB/s)
	slowWindow = 20 * time.Second // of downloading
)

type dlSample struct {
	t time.Time
	n int64
}

// dlMeter measures downloads in a package manager's output, fed line by
// line (line). Not safe for concurrent use.
type dlMeter struct {
	now    func() time.Time
	what   string // what may take long: "the build"
	warned map[string]bool

	need int64 // apt: what "Need to get" announced, for dlstatus

	// The download going on.
	pm      string // its package manager, "" none
	live    bool   // apt: dlstatus gives the bytes so far
	n       int64  // bytes so far
	hosts   map[string]int64
	pending map[string]int64 // apt by Get lines: each host's file in flight
	samples []dlSample
	start   time.Time
	pacSize int64   // pacman: the Total Download Size
	rate    float64 // over the last window; -1 not measured yet
}

func newDLMeter(what string) *dlMeter {
	return &dlMeter{now: time.Now, what: what, warned: map[string]bool{}, rate: -1}
}

// reset ends the download, as a new build step starts. The hosts warned
// about stay.
func (m *dlMeter) reset() {
	m.end()
	m.need = 0
}

func (m *dlMeter) end() {
	m.pm, m.live, m.n, m.hosts, m.pending, m.samples, m.pacSize, m.rate = "", false, 0, nil, nil, nil, 0, -1
}

// begin starts a download of pm, unless one of it goes on.
func (m *dlMeter) begin(pm string) {
	if m.pm == pm {
		return
	}
	m.end()
	m.pm, m.start = pm, m.now()
	m.hosts, m.pending = map[string]int64{}, map[string]int64{}
	m.samples = []dlSample{{m.start, 0}}
}

// slow is the rate while a download goes on slowly ("80 KB/s"), else "".
func (m *dlMeter) slow() string {
	if m.pm == "" || m.rate < 0 || m.rate >= slowRate {
		return ""
	}
	return ui.Rate(m.rate)
}

var (
	aptNeedRe    = regexp.MustCompile(`^Need to get ([0-9.,]+) ?([kMGT]?)B[/ ]`)
	aptGetRe     = regexp.MustCompile(`^Get:\d+ (\S+)`)
	aptGetSizeRe = regexp.MustCompile(`\[([0-9.,]+) ?([kMGT]?)B\]$`)
	aptFetchedRe = regexp.MustCompile(`^Fetched ([0-9.,]+) ?([kMGT]?)B in (.+) \(([0-9.,]+) ?([kMGT]?)B/s\)`)
	aptDurRe     = regexp.MustCompile(`^(\d+)(d|h|min|s)$`)
	// dnf 4: "(3/45): bash-5.1.8-9.el9.x86_64.rpm   1.7 MB/s | 1.7 MB  00:01";
	// dnf 5: "[ 3/45] bash-0:5.2.26-3.fc41.x86_64  100% |  1.7 MiB/s |  1.7 MiB |  00m01s".
	dnfRe = regexp.MustCompile(`([0-9.]+) *([kKMGT]?i?) ?B/s *\| *([0-9.]+) *([kKMGT]?i?) ?B *\|? *([0-9:hms]+)\s*$`)
	// pacman: "Total Download Size:   123.45 MiB".
	pacSizeRe = regexp.MustCompile(`^Total Download Size: *([0-9.]+) ([KMGT]?i?)B$`)
	dnfClock  = regexp.MustCompile(`^(?:(\d+):)?(\d+):(\d+)$|^(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?$`)
)

// line takes a line of output and returns a warning ("" none), without
// the "warning:" tag.
func (m *dlMeter) line(l string) string {
	l = strings.TrimSpace(l)
	if l == "" {
		return ""
	}
	if rest, ok := strings.CutPrefix(l, "dlstatus:"); ok {
		return m.aptStatus(rest)
	}
	if strings.HasPrefix(l, "pmstatus:") {
		// Installing: apt is done downloading.
		if m.pm == "apt" {
			m.end()
		}
		return ""
	}
	if g := aptNeedRe.FindStringSubmatch(l); g != nil {
		m.need, _ = size(g[1], g[2], 1000)
		return ""
	}
	if g := aptGetRe.FindStringSubmatch(l); g != nil {
		return m.aptGet(l, g[1])
	}
	if g := aptFetchedRe.FindStringSubmatch(l); g != nil {
		return m.aptFetched(g)
	}
	if g := dnfRe.FindStringSubmatch(l); g != nil {
		if w, ok := m.dnf(l, g); ok {
			return w
		}
	}
	if g := pacSizeRe.FindStringSubmatch(l); g != nil {
		n, _ := size(g[1], g[2], 1024)
		m.end()
		m.pacSize = n
		return ""
	}
	if l == ":: Retrieving packages..." && m.pacSize > 0 {
		n := m.pacSize
		m.begin("pacman")
		m.pacSize = n
		return ""
	}
	if strings.HasSuffix(l, " downloading...") {
		return ""
	}
	switch m.pm {
	case "pacman":
		// The packages are there: the next step (checking keys) begins.
		w := m.summary(m.now().Sub(m.start), float64(m.pacSize)/m.now().Sub(m.start).Seconds())
		m.end()
		return w
	case "dnf":
		// dnf's downloads are a block of lines: this one ends it, but
		// for its notes on a file ("[MIRROR] …: Curl error", dnf 5's
		// ">>> …").
		if !strings.HasPrefix(l, "[") && !strings.HasPrefix(l, ">>>") {
			m.end()
		}
	}
	return ""
}

// aptStatus takes a dlstatus line, "<n>:<percent>:<text>".
func (m *dlMeter) aptStatus(rest string) string {
	f := strings.SplitN(rest, ":", 3)
	if len(f) < 2 || m.need <= 0 {
		return ""
	}
	pct, err := strconv.ParseFloat(f[1], 64)
	if err != nil {
		return ""
	}
	m.begin("apt")
	m.live = true
	m.n = int64(pct / 100 * float64(m.need))
	return m.sample()
}

// aptGet takes a Get line of the file at u: it starts now, the host's one
// before is done.
func (m *dlMeter) aptGet(l, u string) string {
	host := ""
	if p, err := url.Parse(u); err == nil {
		host = p.Hostname()
	}
	var n int64
	if g := aptGetSizeRe.FindStringSubmatch(l); g != nil {
		n, _ = size(g[1], g[2], 1000)
	}
	m.begin("apt")
	m.hosts[host] += n
	if m.live {
		return ""
	}
	m.n += m.pending[host]
	m.pending[host] = n
	return m.sample()
}

func (m *dlMeter) aptFetched(g []string) string {
	defer func() { m.end(); m.need = 0 }()
	d, ok := aptDuration(g[3])
	if !ok {
		return ""
	}
	rate, _ := size(g[4], g[5], 1000)
	return m.summary(d, float64(rate))
}

// aptDuration reads apt's "3min 35s", "1h 2min 3s", "0s".
func aptDuration(s string) (time.Duration, bool) {
	var d time.Duration
	for _, f := range strings.Fields(s) {
		g := aptDurRe.FindStringSubmatch(f)
		if g == nil {
			return 0, false
		}
		v, _ := strconv.Atoi(g[1])
		unit := map[string]time.Duration{"d": 24 * time.Hour, "h": time.Hour, "min": time.Minute, "s": time.Second}[g[2]]
		d += time.Duration(v) * unit
	}
	return d, true
}

// dnf takes a line of dnf's with a rate and a size: a file done, or the
// Total. ok false: it is not one after all.
func (m *dlMeter) dnf(l string, g []string) (string, bool) {
	d, ok := dnfDuration(g[5])
	if !ok {
		return "", false
	}
	rate, _ := size(g[1], g[2], 1024)
	n, _ := size(g[3], g[4], 1024)
	if strings.HasPrefix(l, "Total ") || strings.Contains(l, "] Total ") {
		w := m.summary(d, float64(rate))
		m.end()
		return w, true
	}
	m.begin("dnf")
	m.n += n
	if w := m.sample(); w != "" || m.rate >= 0 || len(m.samples) > 2 {
		return w, true
	}
	// The first file: a large one alone may be the whole download (a
	// repository's metadata). Later ones may come in parallel, each at a
	// part of the rate.
	return m.summary(d, float64(rate)), true
}

// dnfDuration reads dnf 4's "00:02", "1:02:03" and dnf 5's "00m02s",
// "01h02m".
func dnfDuration(s string) (time.Duration, bool) {
	g := dnfClock.FindStringSubmatch(s)
	if g == nil || s == "" {
		return 0, false
	}
	n := func(s string) time.Duration {
		v, _ := strconv.Atoi(s)
		return time.Duration(v)
	}
	if g[2] != "" {
		return n(g[1])*time.Hour + n(g[2])*time.Minute + n(g[3])*time.Second, true
	}
	return n(g[4])*time.Hour + n(g[5])*time.Minute + n(g[6])*time.Second, true
}

// size reads a size, num with its unit's prefix ("", k, M, Ki, …) in
// steps of kilo (apt counts in 1000, dnf and pacman in 1024).
func size(num, prefix string, kilo float64) (int64, bool) {
	v, err := strconv.ParseFloat(strings.ReplaceAll(num, ",", ""), 64)
	if err != nil {
		return 0, false
	}
	if strings.HasSuffix(prefix, "i") {
		kilo, prefix = 1024, strings.TrimSuffix(prefix, "i")
	}
	switch strings.ToUpper(prefix) {
	case "K":
		v *= kilo
	case "M":
		v *= kilo * kilo
	case "G":
		v *= kilo * kilo * kilo
	case "T":
		v *= kilo * kilo * kilo * kilo
	}
	return int64(v), true
}

// sample takes the bytes so far now and measures the rate over the last
// window, once the download went on for that long.
func (m *dlMeter) sample() string {
	now := m.now()
	m.samples = append(m.samples, dlSample{now, m.n})
	j := -1
	for i, s := range m.samples {
		if now.Sub(s.t) >= slowWindow {
			j = i
		}
	}
	if j < 0 {
		return ""
	}
	s := m.samples[j]
	m.samples = m.samples[j:]
	m.rate = float64(m.n-s.n) / now.Sub(s.t).Seconds()
	if m.rate >= slowRate {
		return ""
	}
	return m.warn(m.rate)
}

// summary takes what a download or a file took, d, at rate.
func (m *dlMeter) summary(d time.Duration, rate float64) string {
	if d < slowWindow || rate >= slowRate {
		return ""
	}
	return m.warn(rate)
}

// warn says the hosts of the download give rate, unless it said so of
// them all already. Without hosts (dnf, pacman, a Fetched line alone) it
// warns only if it did not warn at all yet.
func (m *dlMeter) warn(rate float64) string {
	var hosts []string
	for h := range m.hosts {
		if h != "" {
			hosts = append(hosts, h)
		}
	}
	slices.SortFunc(hosts, func(a, b string) int {
		return cmp.Or(cmp.Compare(m.hosts[b], m.hosts[a]), strings.Compare(a, b))
	})
	keys := hosts
	if len(keys) == 0 {
		if len(m.warned) > 0 {
			return ""
		}
		keys = []string{""}
	}
	if !slices.ContainsFunc(keys, func(h string) bool { return !m.warned[h] }) {
		return ""
	}
	for _, h := range keys {
		m.warned[h] = true
	}
	who, verb := "the package mirror", "gives"
	switch len(hosts) {
	case 0:
	case 1:
		who = hosts[0]
	default:
		who, verb = strings.Join(hosts[:len(hosts)-1], ", ")+" and "+hosts[len(hosts)-1], "give"
	}
	return fmt.Sprintf("%s %s %s; %s may take long", who, verb, ui.Rate(rate), m.what)
}
