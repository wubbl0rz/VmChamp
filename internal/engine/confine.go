package engine

// ConfineProfile is what `vmchamp internal confine` (Confine) leaves a program.
type ConfineProfile struct {
	// RW are the dirs it may open anything in (Landlock).
	RW []string
	// RO are the dirs and files it may read, nothing more (Landlock).
	RO []string
	// NoConnect: it connects no socket (seccomp).
	NoConnect bool
	// Inet: it uses the internet, and no unix socket but those it inherits
	// (seccomp): sockets of IPv4, IPv6 (stream, datagram) and rtnetlink.
	Inet bool
	// NeedLandlock: refuse to run without Landlock (else Confine warns and
	// goes on without the file limit).
	NeedLandlock bool
}

// Flags are p as `vmchamp internal confine`'s flags, before "--".
func (p ConfineProfile) Flags() []string {
	var a []string
	if p.NoConnect {
		a = append(a, "--no-connect")
	}
	if p.Inet {
		a = append(a, "--inet")
	}
	if p.NeedLandlock {
		a = append(a, "--need-landlock")
	}
	for _, d := range p.RW {
		a = append(a, "--rw", d)
	}
	for _, d := range p.RO {
		a = append(a, "--ro", d)
	}
	return a
}
