package guest

import (
	"maps"
	"slices"
	"strings"
)

// Family is a family of the Linuxes vmchamp offers (plan.Distros and
// MoreDistros) as a feature's keys (Target.Keys) see it: the IDs of its
// distros and the nearest relative they name in ID_LIKE. Distros are
// the names of its Linuxes in the settings (plan.Distro.Name), the
// first its default: setup's linux row and a manifest's requires go
// by them.
type Family struct {
	Name    string
	IDs     []string
	Like    string
	Distros []string
}

// Families are the families of the Linuxes vmchamp offers. Ubuntu's
// ID_LIKE is debian: a debian entry covers it unless it has its own.
var Families = []Family{
	{Name: "debian", IDs: []string{"debian"}, Distros: []string{"debian", "debian-oldstable", "debian-testing", "debian-sid"}},
	{Name: "ubuntu", IDs: []string{"ubuntu"}, Like: "debian", Distros: []string{"ubuntu", "ubuntu24", "ubuntu22"}},
	{Name: "fedora", IDs: []string{"fedora"}, Distros: []string{"fedora", "fedora-rawhide"}},
	// AlmaLinux: a RHEL rebuild.
	{Name: "rhel", IDs: []string{"almalinux"}, Like: "rhel", Distros: []string{"alma10", "alma9", "alma8"}},
	// Arch Linux and CachyOS, which builds on it.
	{Name: "arch", IDs: []string{"arch", "cachyos"}, Like: "arch", Distros: []string{"arch", "cachyos"}},
}

// FamilyOf is the name of the family of the Linux named distro (a
// settings name, plan.Distro.Name), "" if none has it.
func FamilyOf(distro string) string {
	for _, f := range Families {
		if slices.Contains(f.Distros, distro) {
			return f.Name
		}
	}
	return ""
}

// covers tells whether the manifest key k matches a distro of fam:
// "default", one of its IDs (also with a version, ubuntu-22.04), its
// relative.
func (fam Family) covers(k string) bool {
	if k == "default" || k == fam.Like {
		return true
	}
	for _, id := range fam.IDs {
		if k == id || strings.HasPrefix(k, id+"-") {
			return true
		}
	}
	return false
}

// entryKeys are the keys f says something under for a target:
// packages, sources, a script or why not (notHere).
func (f *Feature) entryKeys() []string {
	var ks []string
	for _, m := range []func() []string{
		func() []string { return slices.Collect(maps.Keys(f.Packages)) },
		func() []string { return slices.Collect(maps.Keys(f.Sources)) },
		func() []string { return slices.Collect(maps.Keys(f.Script)) },
		func() []string { return slices.Collect(maps.Keys(f.NotHere)) },
	} {
		ks = append(ks, m()...)
	}
	return ks
}

// Families are the names of the Families f has an entry for, in the
// order of Families. A family's distro without one fails to install f
// (Resolve: no entry is an error); one with only a more specific key
// (ubuntu-22.04) counts, though the family's other releases fail.
func (f *Feature) Families() []string {
	ks := f.entryKeys()
	var got []string
	for _, fam := range Families {
		if slices.ContainsFunc(ks, fam.covers) {
			got = append(got, fam.Name)
		}
	}
	return got
}

// FamilyOfID is the name of the family of the distro whose os-release
// ID is id, else of the first of like (ID_LIKE) that a family is or is
// like; "" if none.
func FamilyOfID(id string, like []string) string {
	for _, f := range Families {
		if slices.Contains(f.IDs, id) {
			return f.Name
		}
	}
	for _, l := range like {
		for _, f := range Families {
			if f.Name == l {
				return f.Name
			}
		}
	}
	return ""
}

// PkgOfFamily is the package manager of the family named family: apt,
// dnf or pacman; "" if none is known.
func PkgOfFamily(family string) string {
	switch family {
	case "debian", "ubuntu":
		return "apt"
	case "fedora", "rhel":
		return "dnf"
	case "arch":
		return "pacman"
	}
	return ""
}

// ScriptEnv is what every script of the user's gets of the machine: a
// feature's (as root, at a layer build) and both functions of the
// custom setup: VMCHAMP_FAMILY (Families' names), VMCHAMP_PKG
// (PkgOfFamily), VMCHAMP_KIND (vm or container), VMCHAMP_USER, ID and
// VERSION_ID.
func ScriptEnv(family, kind, user, id, versionID string) []string {
	return []string{
		"VMCHAMP_FAMILY=" + family, "VMCHAMP_PKG=" + PkgOfFamily(family), "VMCHAMP_KIND=" + kind,
		"VMCHAMP_USER=" + user, "ID=" + id, "VERSION_ID=" + versionID,
	}
}
