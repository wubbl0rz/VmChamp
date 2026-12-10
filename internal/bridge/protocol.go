// Package bridge is the host side of vmchamp-open: `vmchamp-open <path>` in a
// machine opens path in the editor on the host (Editors), over ssh, and
// `vmchamp-forward [hostport:]port...` forwards ports of the machine to
// the host's localhost (an ssh -L of its own each), and `vmchamp-copy` puts its stdin
// into the host's clipboard.
//
// The channel is the stdio of one background ssh per machine, the
// management connection, which runs `vmchamp-open --serve` in the machine
// (plan.OpenCommand). The machine is NOT trusted: anything running in it
// can write to that channel. So the host accepts only a few kinds of
// request, checks them strictly, and decides everything else itself.
//
// # Protocol, version 1
//
// Machine -> host (stdout of the ssh), lines ending in "\n":
//
//	vmchamp1 ready <boot>\n       once, when --serve listens
//	vmchamp1 rebooted <boot>\n    instead, when --serve <old> finds that
//	                               the machine booted anew since <old>:
//	                               it then serves nothing and ends
//	vmchamp1 open <base64>\n      open a path
//	vmchamp1 open <base64> <id>\n open a path, and answer id
//	vmchamp1 open <base64> <id> <editor>\n  the same, in that editor
//	vmchamp1 forward <port> <hostport> [<port> <hostport>]... <id>\n
//	                                 forward each port of the machine to
//	                                 localhost:hostport, all or none
//	vmchamp1 unforward <hostport>... <id>\n  end those forwards, all or
//	                                         none
//	vmchamp1 forwards <id>\n        list the forwards
//	vmchamp1 copy <id>\n            put the file vmchamp/c.<id> into the
//	                                 host's clipboard
//	vmchamp1 net rules <id>\n       the network rules (filtered) as the
//	                                 host computes them, comment-free
//	vmchamp1 net blocked <id>\n     what netd refused recently
//	vmchamp1 net test <tcp|udp> <base64> <id>\n  which rule decides a
//	                                 connection to the target
//	                                 (CheckTarget)
//	vmchamp1 notify <base64> <label> <id>\n  show the text <base64> to
//	                                 the user as a notice (Notice):
//	                                 <label> is "-" for none, else
//	                                 base64 too
//	vmchamp1 notify <base64> <label> <id> popup\n  the same in the
//	                                 host's own window (Popup), else
//	                                 as a notice
//	vmchamp1 secret <name> <claim> <id>\n  read the host file listed as
//	                                 <name> (secret.ValidName), once
//	                                 the user says yes: <claim> is
//	                                 base64 of what the machine says
//	                                 asks for it, or "-"
//	vmchamp1 secrets <id>\n         the names listed, with comments
//
// <boot> is the machine's boot id (/proc/sys/kernel/random/boot_id, see
// ValidBoot). The bridge runs the first session as `--serve`, every later
// one as `--serve <boot>` with the boot of the first: a machine rebooted
// inside is set up and checked again (vmchamp start) before a bridge
// serves it, and never serves the old bridge meanwhile.
//
// <base64> is the standard encoding (with padding) of the absolute path in
// the machine; <id> is 1 to MaxID digits (vmchamp-open's PID); <editor>
// is 1 to MaxEditor of a-z: a name of Editors (vmchamp-zed, …), or "menu"
// (vmchamp-open in a terminal; "ask" from older images), see Pick. A port is 1 to 65535 in
// decimal, without leading zeros, a host port at least MinHostPort and
// at most once per request, at most MaxForwards of them. The forward,
// copy and notify requests need an id. What to copy does not fit a
// line: the host reads it itself, at most MaxCopy bytes of UTF-8, with
// `vmchamp-open --copied <id>` over ssh (Config.Fetch). A line is at
// most MaxLine bytes, "\n" included. Lines that do not start with Prefix
// are noise (from a .bashrc, say) and ignored; lines that do but are
// malformed are logged and dropped.
//
// Host -> machine (stdin of the ssh), for a request with an id, once it is
// done:
//
//	vmchamp1 done <id> ok\n
//	vmchamp1 done <id> ok <base64>\n    the same, with text to print
//	                                     (forwards: the list, a line
//	                                     "<hostport> <port> <url>\n"
//	                                     each, no text for none;
//	                                     forward: such a line for each
//	                                     it asked for; <url> is
//	                                     ForwardURL's)
//	vmchamp1 done <id> err <base64>\n   <base64>: what went wrong, one line
//	                                     (each culprit, "; "-separated)
//	vmchamp1 done <id> choose <name>…\n  for "ask": the editors on the
//	                                       host, space-separated; the
//	                                       machine asks again with one;
//	                                       for "menu" also the others,
//	                                       after them, as -<name>
//
// A notify request is answered "ok <base64>" with the way the notice
// went: NoticePopup, NoticeDBus, NoticePty and the pty, NoticeNone (the machine then
// writes to its own terminal), NoticeDropped (over NotifyBurst and
// NotifyRate) or NoticeOff (setting notify); "err" only for a text that
// is empty once filtered (NoticeText). Its text is at most MaxNotifyIn
// bytes before the encoding, its label MaxLabelIn.
//
// A secret request is answered in up to two lines: "asking <ways>"
// (SecretAsking) once the user is asked, then "ok file" (SecretGiven:
// the content waits in vmchamp/s.<id>, which the host wrote over an ssh
// of its own, `vmchamp-open --secret-put <id>`, never in a line) or "no
// <why> <base64>" (SecretNo). A read under a grant gets "ok file" at
// once. A secrets request is answered "ok <base64>" of a line
// "<name>\t<comment>\n" each. The content is never logged.
//
// A net request (vmchamp-info filter) is answered "ok <base64>" with
// JSON (package guest's NetRules, NetBlocked, NetTest), at most
// MaxNetAnswer bytes before the encoding. The host only reads for it:
// nothing in the machine changes rules, groups or the record of blocks.
//
// The EOF of stdin, when the bridge ends, ends --serve.
//
// In the machine, --serve reads requests from the FIFO
// $XDG_RUNTIME_DIR/vmchamp/open (dir 0700, FIFO 0600, the user's), which
// `vmchamp-open <path>` writes one line to. Lines up to PIPE_BUF (4096) are
// written atomically, so concurrent vmchamp-opens do not interleave. The
// answer goes to the FIFO vmchamp/r.<id> that vmchamp-open made and waits
// on; without one in time it says nothing.
package bridge

// Prefix starts every protocol line.
const Prefix = "vmchamp1 "

// MaxLine is the longest line accepted, "\n" included. Longer ones are
// dropped whole.
const MaxLine = 4096

// MaxID is the most digits of a request's id.
const MaxID = 10

// MaxEditor is the longest editor name of a request.
const MaxEditor = 16

// MinHostPort is the lowest port a forward may take on the host: no
// privileged ones for the machine.
const MinHostPort = 1024

// MaxForwards is the most forwards one machine has at a time.
const MaxForwards = 32

// MaxCopy is the most bytes vmchamp-copy puts into the host's clipboard.
const MaxCopy = 1 << 20

// MaxNotifyIn and MaxLabelIn are the most bytes of a notify request's
// text and label (vmchamp-notify cuts them), MaxNotify and MaxLabel the
// most runes the notice shows of them (NoticeText, NoticeLabel).
const MaxNotifyIn, MaxLabelIn, MaxNotify, MaxLabel = 2048, 128, 200, 32

// Notices a machine may show (vmchamp-notify): NotifyBurst at once, then
// NotifyRate a second (one every 5 s), counted apart from copies, editors
// and forwards. More are dropped.
const NotifyBurst, NotifyRate = 5, 0.2

// The ways a notice goes (the answer to a notify request).
const (
	NoticeDBus    = "dbus"    // the desktop's notification server
	NoticePty     = "pty"     // OSC 777 to the user's login terminal on the host, "pty /dev/pts/N"
	NoticePopup   = "popup"   // the host's own window on an X display (notify ... popup)
	NoticeNone    = "none"    // nobody to tell on the host
	NoticeDropped = "dropped" // over the rate limit
	NoticeOff     = "off"     // setting notify no
)

// MaxClaimIn is the most bytes of a secret request's claim.
const MaxClaimIn = 160

// The words of a no to a secret request (SecretNo): the machine maps them
// to vmchamp-secret's exit status.
const (
	SecretDenied  = "denied"  // by the user, dismissed, or too soon after a no: exit 1
	SecretTimeout = "timeout" // nobody answered in SecretWait: exit 1
	SecretUnknown = "unknown" // no such name listed, or a bad one: exit 2
	SecretNobody  = "nobody"  // no one to ask on the host: exit 3
	SecretBusy    = "busy"    // too many questions open, or one for that name: exit 4
	SecretLimit   = "limit"   // over the rate limit: exit 4
	SecretRefused = "refused" // the path rules, a missing file, a source that does not read: exit 4
	SecretError   = "error"   // anything else: exit 4
)

// The ways a secret question goes (SecretAsking).
const (
	WayDesktop = "desktop" // a desktop notice with buttons
	WayNotice  = "notice"  // a plain notice that says where to answer
	WayPending = "pending" // vmchamp secret pending, at a terminal on the host
)

// MaxTarget is the longest target of a net test request.
const MaxTarget = 256

// MaxNetAnswer is the most bytes of JSON a net request is answered
// with.
const MaxNetAnswer = 64 << 10

// What a net request asks for.
const (
	NetRules   = "rules"
	NetBlocked = "blocked"
	NetTest    = "test"
)

// MaxPath is the longest path accepted, in bytes. vmchamp-open refuses longer
// ones itself; the host checks again.
const MaxPath = 2048

// FIFO is where the FIFO lives in the machine, relative to
// $XDG_RUNTIME_DIR.
const FIFO = "vmchamp/open"
