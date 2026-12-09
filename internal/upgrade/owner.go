package upgrade

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// Owner is the package manager that installed a file.
type Owner struct {
	Manager string // what installed it, as the user knows it: apt, dnf, rpm, pacman, Homebrew, Nix
	Package string // its package, "" if not known
	Update  string // how to update it: "sudo apt update && sudo apt install vmchamp"
}

// Message is self upgrade's refusal for path that o installed.
func (o Owner) Message(path string) string {
	pkg := ""
	if o.Package != "" {
		pkg = " (package " + o.Package + ")"
	}
	return path + " is installed by " + o.Manager + pkg + ": update it with " + o.Update
}

// For tests: how a package manager is asked.
var (
	lookPath = exec.LookPath
	query    = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, name, args...).Output()
	}
)

// PackageOwner is the package manager that owns one of paths (the
// executable as started, and its real path), nil if none does. Paths
// under Homebrew's Cellar or the Nix store are theirs; else dpkg, rpm
// and pacman are asked, those of them this host has.
func PackageOwner(ctx context.Context, paths ...string) *Owner {
	for _, p := range paths {
		switch {
		case strings.Contains(p, "/Cellar/"):
			return &Owner{Manager: "Homebrew", Update: "brew upgrade vmchamp"}
		case strings.HasPrefix(p, "/nix/store/"):
			return &Owner{Manager: "Nix", Update: "Nix"}
		}
	}
	for _, p := range paths {
		if o := dpkgOwner(ctx, p); o != nil {
			return o
		}
		if o := rpmOwner(ctx, p); o != nil {
			return o
		}
		if o := pacmanOwner(ctx, p); o != nil {
			return o
		}
	}
	return nil
}

// dpkgOwner asks dpkg-query -S, which answers "pkg[, pkg]: path".
func dpkgOwner(ctx context.Context, path string) *Owner {
	if _, err := lookPath("dpkg-query"); err != nil {
		return nil
	}
	out, err := query(ctx, "dpkg-query", "-S", path)
	if err != nil {
		return nil
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		pkgs, p, ok := strings.Cut(line, ": ")
		// Not "diversion by …" nor another path that matched.
		if ok && p == path && !strings.HasPrefix(pkgs, "diversion ") {
			pkg, _, _ := strings.Cut(pkgs, ",")
			pkg = strings.TrimSpace(pkg)
			// install, not upgrade: "apt upgrade vmchamp" upgrades every
			// package; install takes the newer vmchamp alone.
			return &Owner{Manager: "apt", Package: pkg, Update: "sudo apt update && sudo apt install " + pkg}
		}
	}
	return nil
}

// rpmOwner asks rpm -qf, which fails for a file no package has. The
// update names dnf (Fedora, RHEL, AlmaLinux) or zypper (openSUSE), the
// one this host has; dnf with --refresh, as it may keep a repo's
// metadata for days.
func rpmOwner(ctx context.Context, path string) *Owner {
	if _, err := lookPath("rpm"); err != nil {
		return nil
	}
	out, err := query(ctx, "rpm", "-qf", "--queryformat", "%{NAME}\n", path)
	if err != nil {
		return nil
	}
	pkg, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if pkg == "" || strings.Contains(pkg, " ") {
		return nil // "file … is not owned by any package"
	}
	if _, err := lookPath("dnf"); err == nil {
		return &Owner{Manager: "dnf", Package: pkg, Update: "sudo dnf upgrade --refresh " + pkg}
	}
	if _, err := lookPath("zypper"); err == nil {
		return &Owner{Manager: "zypper", Package: pkg, Update: "sudo zypper refresh && sudo zypper update " + pkg}
	}
	return &Owner{Manager: "rpm", Package: pkg, Update: "your package manager (dnf, zypper)"}
}

// pacmanOwner asks pacman -Qqo, which fails for a file no package has.
// A foreign package (pacman -Qqm: in no sync database, vmchamp-bin and
// vmchamp-git from the AUR) is not updated by pacman -Syu: the update
// names an AUR helper, with --devel for a -git package (its pkgver comes
// from the checkout, so the helper must look at the repository).
func pacmanOwner(ctx context.Context, path string) *Owner {
	if _, err := lookPath("pacman"); err != nil {
		return nil
	}
	out, err := query(ctx, "pacman", "-Qqo", path)
	if err != nil {
		return nil
	}
	pkg := strings.TrimSpace(string(out))
	if pkg == "" || strings.Contains(pkg, " ") {
		return nil
	}
	foreign, err := query(ctx, "pacman", "-Qqm", pkg)
	if err != nil || strings.TrimSpace(string(foreign)) != pkg {
		return &Owner{Manager: "pacman", Package: pkg, Update: "sudo pacman -Syu"}
	}
	update := "your AUR helper (yay -Syu, paru -Syu) or makepkg -si in its AUR clone"
	if strings.HasSuffix(pkg, "-git") {
		update = "your AUR helper (yay -Syu --devel, paru -Syu --devel) or makepkg -si in its AUR clone"
	}
	return &Owner{Manager: "pacman", Package: pkg, Update: update}
}
