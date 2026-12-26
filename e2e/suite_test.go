//go:build e2e

package e2e

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/plan"
	"github.com/wubbl0rz/VmChamp/internal/runcfg"
)

// The suite's settings, all from the environment (docs/dev/testing.md).
const (
	envBin       = "VMCHAMP_LIVE_BIN"       // a vmchamp to test instead of building one
	envDistros   = "VMCHAMP_LIVE_DISTROS"   // debian (default), a list, or all
	envBackends  = "VMCHAMP_LIVE_BACKENDS"  // vm (default), docker, podman, comma-separated
	envMode      = "VMCHAMP_LIVE_MODE"      // short (default), full or weekly
	envDir       = "VMCHAMP_LIVE_DIR"       // where the suite's root goes (default /var/tmp)
	envCache     = "VMCHAMP_LIVE_CACHE"     // 1 or a dir: a cache kept across runs (builder, bases)
	envKeep      = "VMCHAMP_LIVE_KEEP"      // 1: keep the root (logs) after the run
	envInternet  = "VMCHAMP_LIVE_INTERNET"  // a URL the internet modes must reach
	envDenied    = "VMCHAMP_LIVE_DENIED"    // a URL filtered must refuse
	envMachines  = "VMCHAMP_LIVE_MACHINES"  // how many machines run at once
	envReboots   = "VMCHAMP_LIVE_REBOOTS"   // reboots inside in a row (vm and container)
	envPodman    = "VMCHAMP_LIVE_PODMAN"    // podman's API socket (unix://...)
	envMemory    = "VMCHAMP_LIVE_MEMORY"    // MiB per vm machine (default 1536)
	envParallelD = "VMCHAMP_LIVE_PARALLEL"  // distros at once (default 1)
	envNoPrune   = "VMCHAMP_LIVE_NO_PRUNE"  // 1: keep builder data and base disks between distros
	envMaxDistro = "VMCHAMP_LIVE_DISTRO_TO" // timeout per distro (default 40m short, 75m full)
)

// config is the suite's scope, read once by TestMain.
type config struct {
	distros    []*plan.Distro
	backends   []string
	full       bool // full or weekly
	weekly     bool // weekly: full, and what only the weekly run does
	dir        string
	cache      string
	keep       bool
	internet   string // URL
	denied     string // URL
	machines   int
	reboots    int // a vm's reboots inside in a row
	ctrReboots int // a container's (each takes about 1m45s)
	memMiB     int
	parallel   int
	prune      bool
	cacheMax   int // GiB
	distroTO   time.Duration
	dockerURL  string // DOCKER_HOST of backend container on Docker
	podmanURL  string
}

var cfg config

// The isolated environment of one run: everything vmchamp writes lies
// under root (and run, the short runtime dir), which the run removes.
var live *suite

type suite struct {
	id      string // 4 hex digits, in every machine name
	root    string
	run     string // XDG_RUNTIME_DIR: short, for unix sockets
	bin     string
	probe   string // the static probe binary (e2e/probe)
	home    string
	cache   string
	config  string
	data    string
	fakeBin string // fake wl-copy, zed, xdg-open, editors
	fakeOut string // what the fakes received
	bus     string // the address of the fake session bus (startFakeBus)

	slots *slotPool // machines that may run at once
	mains *slotPool // main machines that may hold slots at once (mainsCap)
	// pairMu: one story at a time takes its two machines (newMachinePair).
	pairMu sync.Mutex

	mu       sync.Mutex
	machines map[string]*machine // by name, all made (removed or not)
	engines  map[string]bool     // the engines the run used (engineReady)

	cleanOnce sync.Once
	hurry     atomic.Bool // the cleanup kills, no time for rm

	// stories counts the distro/backend stories running now (busy); see buildingElsewhere.
	stories atomic.Int32
	// baseUsers counts, per vm distro, the stories still to use its base disk.
	baseUsers map[string]int
}

func TestMain(m *testing.M) {
	if dir := os.Getenv(netdCageEnv); dir != "" {
		os.Exit(netdCageProbe(dir))
	}
	if run := os.Getenv(cageEnv); run != "" {
		os.Exit(cageProbe(run)) // this binary in vsockd's cage (vsockCage)
	}
	flag.Parse()
	os.Exit(runSuite(m))
}

func runSuite(m *testing.M) int {
	var err error
	if cfg, err = loadConfig(); err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		return 2
	}
	cleanStale(cfg.dir)
	live, err = newSuite()
	if live != nil {
		defer live.cleanup()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		return 1
	}
	fmt.Printf("e2e: root %s, runtime dir %s, distros %s, backends %s, mode %s, %d machines at once\n",
		live.root, live.run, distroNames(cfg.distros), strings.Join(cfg.backends, ","), mode(), cfg.machines)
	// go test's own timeout panics without running any cleanup: stop
	// short of it, clean up, and fail.
	if f := flag.Lookup("test.timeout"); f != nil {
		if d, ok := f.Value.(flag.Getter).Get().(time.Duration); ok && d > 0 {
			margin := min(d/10, 2*time.Minute)
			time.AfterFunc(d-margin, func() {
				fmt.Fprintf(os.Stderr, "\ne2e: %v of -timeout %v reached: cleaning up and failing\n", d-margin, d)
				live.hurry.Store(true) // no time for rm
				live.cleanup()
				os.Exit(1)
			})
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		s := <-sig
		fmt.Fprintf(os.Stderr, "\ne2e: %v: cleaning up\n", s)
		live.hurry.Store(true)
		live.cleanup()
		os.Exit(2)
	}()
	return m.Run()
}

func mode() string {
	switch {
	case cfg.weekly:
		return "weekly"
	case cfg.full:
		return "full"
	}
	return "short"
}

// hostSideDistro runs the distro-independent host-side checks (commands,
// bridge, netd, host files): Debian, else the run's first distro.
func hostSideDistro() *plan.Distro {
	for _, d := range cfg.distros {
		if d.Name == plan.Debian.Name {
			return d
		}
	}
	return cfg.distros[0]
}

// busy counts a story as running until t ends (suite.stories).
func busy(t *testing.T) {
	live.stories.Add(1)
	t.Cleanup(func() { live.stories.Add(-1) })
}

// holdBase notes a story will use d's base disk. Call before t.Parallel so
// one story ending does not prune a base another still waits for.
func holdBase(d *plan.Distro) {
	live.mu.Lock()
	defer live.mu.Unlock()
	live.baseUsers[d.Name]++
}

// dropBase ends a holdBase; the distro's last one prunes base.
func dropBase(d *plan.Distro, base string) {
	live.mu.Lock()
	live.baseUsers[d.Name]--
	last := live.baseUsers[d.Name] <= 0
	live.mu.Unlock()
	if last {
		pruneBase(base)
	}
}

func distroNames(ds []*plan.Distro) string {
	var n []string
	for _, d := range ds {
		n = append(n, d.Name)
	}
	return strings.Join(n, ",")
}

func loadConfig() (config, error) {
	c := config{
		dir:      cmpEnv(envDir, "/var/tmp"),
		keep:     os.Getenv(envKeep) == "1",
		internet: cmpEnv(envInternet, "https://deb.debian.org/debian/"),
		denied:   cmpEnv(envDenied, "https://example.com/"),
		prune:    os.Getenv(envNoPrune) != "1",
	}
	switch m := cmpEnv(envMode, "short"); m {
	case "short":
	case "full":
		c.full = true
	case "weekly":
		c.full, c.weekly = true, true
	default:
		return c, fmt.Errorf("%s=%q: short, full or weekly", envMode, m)
	}
	names := strings.Split(cmpEnv(envDistros, "debian"), ",")
	if len(names) == 1 && names[0] == "all" {
		names = nil
		for _, d := range slices.Concat(plan.Distros, plan.MoreDistros) {
			if d.Supported() {
				names = append(names, d.Name)
			}
		}
	}
	for _, n := range names {
		d := plan.DistroByName(strings.TrimSpace(n))
		if d == nil {
			return c, fmt.Errorf("%s: no distro %q", envDistros, n)
		}
		if !d.Supported() {
			return c, fmt.Errorf("%s: %s does not run on %s", envDistros, n, runtime.GOARCH)
		}
		c.distros = append(c.distros, d)
	}
	for _, b := range strings.Split(cmpEnv(envBackends, "vm"), ",") {
		switch b = strings.TrimSpace(b); b {
		case "vm", "docker", "podman":
			c.backends = append(c.backends, b)
		default:
			return c, fmt.Errorf("%s: no backend %q (vm, docker, podman)", envBackends, b)
		}
	}
	for _, u := range []string{c.internet, c.denied} {
		if p, err := url.Parse(u); err != nil || p.Host == "" || (p.Scheme != "http" && p.Scheme != "https") {
			return c, fmt.Errorf("%q is not an http(s) URL", u)
		}
	}
	var err error
	if c.cache, err = cacheDir(os.Getenv(envCache), c.dir); err != nil {
		return c, err
	}
	if c.cacheMax, err = intEnv(envCacheMax, cacheMaxGiB); err != nil {
		return c, err
	}
	if c.memMiB, err = intEnv(envMemory, 1536); err != nil {
		return c, err
	}
	if c.reboots, err = intEnv(envReboots, map[bool]int{false: 1, true: 3}[c.full]); err != nil {
		return c, err
	}
	// A container's reboot takes about 1m45s: one, three in the weekly run.
	if c.ctrReboots, err = intEnv(envReboots, map[bool]int{false: 1, true: 3}[c.weekly]); err != nil {
		return c, err
	}
	if c.parallel, err = intEnv(envParallelD, 1); err != nil {
		return c, err
	}
	if c.machines, err = intEnv(envMachines, defaultMachines(c.memMiB, c.dir)); err != nil {
		return c, err
	}
	if c.machines < minMachines {
		return c, fmt.Errorf("%s=%d: want %d at least (a main machine runs beside the isolated story's two)", envMachines, c.machines, minMachines)
	}
	to := map[bool]time.Duration{false: 40 * time.Minute, true: 75 * time.Minute}[c.full]
	if v := os.Getenv(envMaxDistro); v != "" {
		if to, err = time.ParseDuration(v); err != nil {
			return c, fmt.Errorf("%s: %v", envMaxDistro, err)
		}
	}
	c.distroTO = to
	c.dockerURL = os.Getenv("DOCKER_HOST")
	c.podmanURL = os.Getenv(envPodman)
	if c.podmanURL == "" {
		if run := os.Getenv("XDG_RUNTIME_DIR"); run != "" {
			c.podmanURL = "unix://" + filepath.Join(run, "podman", "podman.sock")
		}
	}
	return c, nil
}

func cmpEnv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func intEnv(k string, def int) (int, error) {
	v := os.Getenv(k)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s=%q: want a number above 0", k, v)
	}
	return n, nil
}

// defaultMachines fits machines of memMiB beside the builder (4 GiB) and
// the host, and on dir's disk (~1 GiB each, after 5 GiB builder data + 2 spare).
func defaultMachines(memMiB int, dir string) int {
	n := 2
	if avail := memAvailableMiB(); avail > 0 {
		n = (avail - 4096 - 1024) / (memMiB + 256)
	}
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) == nil {
		free := int(st.Bavail * uint64(st.Bsize) >> 30)
		if os.Getenv(envCache) == "" {
			free -= 5 // a new builder data disk
		}
		n = min(n, free-2)
	}
	// A main machine beside the isolated story's filtered and closed one.
	return max(minMachines, min(6, n))
}

func memAvailableMiB() int {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "MemAvailable:"); ok {
			kb, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(v), " kB"))
			return kb / 1024
		}
	}
	return 0
}

// newSuite makes the isolated dirs, builds vmchamp (or takes
// VMCHAMP_LIVE_BIN) and the probe, and writes the fakes.
func newSuite() (*suite, error) {
	b := make([]byte, 2)
	rand.Read(b)
	s := &suite{id: hex.EncodeToString(b), machines: map[string]*machine{}, engines: map[string]bool{}, baseUsers: map[string]int{}}
	s.slots = newSlotPool(cfg.machines)
	s.mains = newSlotPool(mainsCap(cfg.machines))
	var err error
	if s.root, err = os.MkdirTemp(cfg.dir, "vmchamp-live-"+s.id+"-"); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(s.root, ownerFile), []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		return s, err
	}
	// The runtime dir holds unix sockets: sun_path is 108 bytes, and
	// vmchamp puts <run>/vmchamp/<12 hex>/<socket> there.
	base := "/tmp"
	if r := fmt.Sprintf("/run/user/%d", os.Getuid()); isDir(r) {
		base = r
	}
	if s.run, err = os.MkdirTemp(base, "vmcl-"+s.id+"-"); err != nil {
		return s, err
	}
	if err := os.WriteFile(filepath.Join(s.root, runFile), []byte(s.run), 0o644); err != nil {
		return s, err
	}
	s.home = filepath.Join(s.root, "home")
	s.cache = filepath.Join(s.root, "cache")
	if cfg.cache != "" {
		s.cache = cfg.cache
		if err = openCache(s.cache, cfg.cacheMax); err != nil {
			return s, err
		}
	}
	s.config = filepath.Join(s.root, "config")
	s.data = filepath.Join(s.root, "data")
	s.fakeBin = filepath.Join(s.root, "fakebin")
	s.fakeOut = filepath.Join(s.root, "fake-out")
	for _, d := range []string{s.home, s.cache, s.config, s.data, s.fakeBin, s.fakeOut, filepath.Join(s.root, "p"), filepath.Join(s.root, "bin")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return s, err
		}
	}
	// A git identity, as a user has: commits on the host (clone mode).
	if err := os.WriteFile(filepath.Join(s.home, ".gitconfig"), []byte("[user]\n\tname = vmchamp live\n\temail = live@vmchamp.invalid\n[init]\n\tdefaultBranch = main\n"), 0o644); err != nil {
		return s, err
	}
	if err := writeFakes(s.fakeBin, s.fakeOut); err != nil {
		return s, err
	}
	if s.bus, err = startFakeBus(s.root, filepath.Join(s.run, "bus"), s.fakeOut); err != nil {
		return s, err
	}
	if s.bin, err = buildVmchamp(filepath.Join(s.root, "bin")); err != nil {
		return s, err
	}
	if s.probe, err = buildProbe(filepath.Join(s.root, "bin")); err != nil {
		return s, err
	}
	return s, nil
}

// Files in the root that tell a later run whose it was.
const (
	ownerFile = "owner.pid" // the test process
	runFile   = "rundir"    // the runtime dir
)

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// repoRoot is the module's root: this package is e2e/ in it.
func repoRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Dir(wd), nil
}

func buildVmchamp(dir string) (string, error) {
	out := filepath.Join(dir, "vmchamp")
	if bin := os.Getenv(envBin); bin != "" {
		// Copied: helpers (netd, vsockd, the bridge) run from its path,
		// which the cleanup recognises by the root.
		b, err := os.ReadFile(bin)
		if err != nil {
			return "", err
		}
		return out, os.WriteFile(out, b, 0o755)
	}
	root, err := repoRoot()
	if err != nil {
		return "", err
	}
	tags := "vmassets"
	if _, err := os.Stat(filepath.Join(root, "internal/engine/vmassets/vmassets-"+runtime.GOARCH+".tar.xz")); err != nil {
		if slices.Contains(cfg.backends, "vm") {
			return "", fmt.Errorf("no internal/engine/vmassets/vmassets-%s.tar.xz: build.sh makes it (or set %s)", runtime.GOARCH, envBin)
		}
		tags = ""
	}
	return out, goBuild(root, out, tags, "./cmd/vmchamp")
}

func buildProbe(dir string) (string, error) {
	root, err := repoRoot()
	if err != nil {
		return "", err
	}
	out := filepath.Join(dir, "probe")
	return out, goBuild(root, out, "", "./e2e/probe")
}

func goBuild(root, out, tags, pkg string) error {
	t0 := time.Now()
	cmd := exec.Command("go", "build", "-trimpath", "-tags", tags, "-o", out, pkg)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build %s: %v\n%s", pkg, err, b)
	}
	fmt.Printf("e2e: built %s in %v\n", pkg, time.Since(t0).Round(time.Second))
	return nil
}

// cleanup removes everything the run made (machines, engine objects,
// leftover processes, dirs), also after a failure, timeout or signal. Once.
func (s *suite) cleanup() {
	s.cleanOnce.Do(func() {
		s.mu.Lock()
		ms := make([]*machine, 0, len(s.machines))
		for _, m := range s.machines {
			ms = append(ms, m)
		}
		s.mu.Unlock()
		for _, m := range ms {
			m.forceRemove()
		}
		for b := range s.engines {
			s.cleanEngine(b)
		}
		setups := s.setupRunDirs()
		marks := s.markers()
		for _, d := range setups {
			marks = append(marks, d+"/") // a setup's ssh agent (-a its socket)
		}
		if n := killUnder(marks...); n > 0 {
			fmt.Fprintf(os.Stderr, "e2e: killed %d processes left over\n", n)
		}
		for _, d := range setups {
			if err := os.RemoveAll(d); err != nil {
				fmt.Fprintf(os.Stderr, "e2e: the setup's runtime dir %s stays: %v\n", d, err)
			}
		}
		if cfg.keep {
			fmt.Printf("e2e: kept %s (%s=1)\n", s.root, envKeep)
		} else {
			removeAll(s.root)
		}
		os.RemoveAll(s.run)
	})
}

// setupRunRe is the name of a setup's runtime dir (engine.AuthDir).
var setupRunRe = regexp.MustCompile(`^setup-[0-9a-f]{12}$`)

// setupRunDirs are the runtime dirs of this run's own setups: vmchamp
// keeps a setup's auth dir (the login machine's lock, the ssh agent's
// sockets) in the user's vmchamp dir whatever XDG_RUNTIME_DIR says
// (engine.AuthDir: /run/user/UID/vmchamp/setup-<12 hex>, else /tmp's), so
// it is not under the run's root or runtime dir. The run's setup and each
// that a test moved a machine into (isolate, its own config dir); about
// 90 of them were left by the runs up to 2026-12-15 (weekly4-F7).
func (s *suite) setupRunDirs() []string {
	subs := map[string]bool{}
	add := func(su runcfg.Setup) {
		if sub := filepath.Base(su.Dir); su.Own && setupRunRe.MatchString(sub) {
			subs[sub] = true
		}
	}
	add(runcfg.SetupOf(s.home, filepath.Join(s.config, "vmchamp")))
	s.mu.Lock()
	for _, m := range s.machines {
		add(m.sshSetup())
	}
	s.mu.Unlock()
	var dirs []string
	for _, base := range []string{fmt.Sprintf("/run/user/%d/vmchamp", os.Getuid()), fmt.Sprintf("/tmp/vmchamp-%d", os.Getuid())} {
		for sub := range subs {
			if d := filepath.Join(base, sub); isDir(d) {
				dirs = append(dirs, d)
			}
		}
	}
	slices.Sort(dirs)
	return dirs
}

// markers are the paths that a process of this run has in its argv or
// exe: the root and the runtime dir (and a kept cache).
func (s *suite) markers() []string {
	m := []string{s.root + "/", s.run + "/"}
	if cfg.cache != "" {
		m = append(m, cfg.cache+"/")
	}
	return m
}

// cleanStale cleans up after runs in dir that ended without their
// cleanup (SIGKILL, a crash): their test process is gone.
func cleanStale(dir string) {
	roots, _ := filepath.Glob(filepath.Join(dir, "vmchamp-live-*"))
	for _, root := range roots {
		b, err := os.ReadFile(filepath.Join(root, ownerFile))
		if err != nil {
			continue
		}
		pid, err := strconv.Atoi(string(b))
		if err == nil && syscall.Kill(pid, 0) == nil {
			continue // that run is still on
		}
		marks := []string{root + "/"}
		if r, err := os.ReadFile(filepath.Join(root, runFile)); err == nil && len(r) > 0 {
			marks = append(marks, string(r)+"/")
			defer os.RemoveAll(string(r))
		}
		n := killUnder(marks...)
		fmt.Printf("e2e: removing %s of an earlier run (%d processes killed)\n", root, n)
		removeAll(root)
	}
}

// removeAll is os.RemoveAll, making read-only dirs (Go's module cache
// in a home, say) writable when that is what failed.
func removeAll(dir string) {
	if os.RemoveAll(dir) == nil {
		return
	}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			os.Chmod(p, 0o755)
		}
		return nil
	})
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: removing %s: %v\n", dir, err)
	}
}

// killUnder SIGKILLs this user's processes (not our ancestors) whose exe or
// argv names a path under marks, until none is left or 20s pass; returns the count.
func killUnder(marks ...string) int {
	killed := map[int]bool{}
	skip := ancestors()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		pids := procsUnder(marks, skip)
		if len(pids) == 0 {
			break
		}
		for _, p := range pids {
			syscall.Kill(p, syscall.SIGKILL)
			killed[p] = true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return len(killed)
}

// procsUnder lists the processes killUnder kills, zombies left out.
func procsUnder(marks []string, skip map[int]bool) []int {
	ents, _ := os.ReadDir("/proc")
	var pids []int
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || skip[pid] {
			continue
		}
		if procMatches(pid, marks) {
			pids = append(pids, pid)
		}
	}
	return pids
}

func procMatches(pid int, marks []string) bool {
	dir := "/proc/" + strconv.Itoa(pid)
	var st syscall.Stat_t
	if syscall.Stat(dir, &st) != nil || int(st.Uid) != os.Getuid() {
		return false
	}
	if b, err := os.ReadFile(dir + "/stat"); err == nil {
		// "pid (comm) S ...": a zombie is gone but for its parent's wait.
		if i := strings.LastIndexByte(string(b), ')'); i > 0 && strings.HasPrefix(string(b[i+1:]), " Z") {
			return false
		}
	}
	cmdline, _ := os.ReadFile(dir + "/cmdline")
	exe, _ := os.Readlink(dir + "/exe")
	text := string(cmdline) + "\x00" + exe
	for _, m := range marks {
		if strings.Contains(text, m) || strings.Contains(text+"/", m) {
			return true
		}
	}
	return false
}

// ancestors are this process and its parents.
func ancestors() map[int]bool {
	a := map[int]bool{}
	for pid := os.Getpid(); pid > 1 && !a[pid]; {
		a[pid] = true
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			break
		}
		i := strings.LastIndexByte(string(b), ')')
		f := strings.Fields(string(b[i+1:]))
		if len(f) < 2 {
			break
		}
		pid, _ = strconv.Atoi(f[1])
	}
	return a
}
