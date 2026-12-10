package plan

// Features (setting features=, the only way to them): what the guest
// binary's install (vmchamp internal guest install) puts into a machine, once per base and set of features, into a
// cached layer that every project with the same of both starts from. A
// container's layer is an image on the base image (LayerRepo), a vm's a
// qcow2 overlay on the base disk (engine's layer disks). LayerScript is
// what builds one, the same on both backends, as root, like a step of
// the base: in a build container of the engine, or a VM of its own on
// network internet, never under the project's network mode.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/shq"
)

// LayerRepo is the repository of the containers' feature layers, tagged
// by LayerKey.
const LayerRepo = "vmchamp-layer"

// LayerImage is the image of the layer key.
func LayerImage(key string) string { return LayerRepo + ":" + key }

// Labels of a container's layer image: its key, its prekey (what it
// is of, without the sources), the base image's ID it is on, the
// features' sources (JSON) and its distro (os-release, base64): what
// start looks for and checks before it uses one. A machine made of a
// layer has LayerLabel too.
const (
	LayerLabel        = "vmchamp.layer"
	LayerPrekeyLabel  = "vmchamp.layer-prekey"
	LayerBaseLabel    = "vmchamp.layer-base"
	LayerSourcesLabel = "vmchamp.layer-sources"
	LayerTargetLabel  = "vmchamp.layer-target"
)

// FeatureSet is a project's features as a layer and MachineHash take
// them: by name (sorted, once each), with their manifest's hash.
type FeatureSet []FeatureRef

// FeatureRef is one feature of a FeatureSet. Raw is a user's feature's
// manifest, which goes into the machine (nil: a built-in). Engine is
// guest.EngineVersion (how vmchamp internal guest install applies it).
type FeatureRef struct {
	Name, Hash string
	Raw        []byte
	Engine     int
}

// PodmanStorageDir is where the feature podman (features/podman.toml)
// keeps each user's rootless storage (<dir>/<user>/storage): on the
// machine's own disk, not in the home, which is the host's (virtiofs in
// a vm, where Podman's lchown fails). A container machine has a volume
// there (engine).
const PodmanStorageDir = "/var/lib/vmchamp-podman"

// UserFeaturesDir is UserFeaturesDir: where a machine has the
// user's own features.
const UserFeaturesDir = "/etc/vmchamp/features"

// appliedFile is guest.AppliedFile: what the layer build installed.
const appliedFile = "/var/lib/vmchamp/install/applied.json"

// Names are fs's names.
func (fs FeatureSet) Names() []string {
	n := make([]string, len(fs))
	for i, f := range fs {
		n[i] = f.Name
	}
	return n
}

// text is fs as a key takes it: a line per feature, its name and hash,
// and the engine's version.
func (fs FeatureSet) text() string {
	if len(fs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("install engine " + strconv.Itoa(fs[0].Engine) + "\n")
	for _, f := range fs {
		b.WriteString("feature " + f.Name + " " + f.Hash + "\n")
	}
	return b.String()
}

// LayerPrekey identifies the layer of fs on the base image baseID: the
// base, the features with their manifests' hashes, the install engine's
// version and LayerRev. The sources the features take (LayerKey) are
// known once probed.
func LayerPrekey(baseID string, fs FeatureSet) string {
	return Hash("layer rev " + strconv.Itoa(LayerRev) + "\nbase " + baseID + "\n" + fs.text())
}

// LayerRev is the revision of LayerScript and of how a layer is made: a
// new one builds new layers.
const LayerRev = 5 // bump when how a feature layer is built changes

// LayerKey identifies a layer: its prekey and the source (Source.Name)
// each feature with sources took. Two layers of one prekey differ when a
// source has the release now that had not before (the vendor's
// repository, say).
func LayerKey(prekey string, sources map[string]string) string {
	var b strings.Builder
	b.WriteString("prekey " + prekey + "\n")
	for _, n := range slices.Sorted(maps.Keys(sources)) {
		b.WriteString("source " + n + "=" + sources[n] + "\n")
	}
	return Hash(b.String())
}

// FreshLayerKey is the key of a layer made anew (start --recreate) of
// key's prekey and sources at built: one of its own, for the vm
// backend's layer dirs, which machines' disks name and which therefore
// cannot be replaced in place.
func FreshLayerKey(key, built string) string {
	return Hash("layer " + key + "\nfresh " + built + "\n")
}

// layerMark starts the lines of LayerScript's output that tell the host
// what the layer has (ParseLayerInfo): "os-release <base64>" and
// "applied <base64>" (appliedFile).
const layerMark = "::vmchamp::layer "

// LayerHomeWrite is the start of LayerScript's error when the features
// wrote under /home or /root.
const LayerHomeWrite = "vmchamp: the features wrote into /home or /root"

// LayerScript is what makes a layer of fs, run as root (sh -c) on the
// base, user being the machine's user (who joins the features' groups):
// it puts the user's features of fs into UserFeaturesDir, runs the guest
// binary's install (GuestBin, there at a layer build on both backends),
// and fails if that wrote anything under /home or
// /root: a machine's home is the host's, mounted over the image's, so
// what lands there would be hidden (and root's home is no place for a
// shared layer either). Files the install made or changed there count,
// by their change time (which unpacking cannot set back). Last it prints
// what the layer has (ParseLayerInfo).
func LayerScript(user, kind string, fs FeatureSet) string {
	lines := []string{
		"set -e",
		"umask 022",
		"mkdir -p " + UserFeaturesDir,
	}
	for _, f := range fs {
		if f.Raw != nil {
			lines = append(lines, "printf '%s' "+shq.Quote(base64.StdEncoding.EncodeToString(f.Raw))+" | base64 -d > "+
				shq.Quote(path.Join(UserFeaturesDir, f.Name+".toml")))
		}
	}
	lines = append(lines,
		// The mark is the start: outside the dirs it looks at.
		"m=$(mktemp /var/tmp/vmchamp-layer.XXXXXX)",
		`trap 'rm -f "$m"' EXIT`,
		// sync: the mark's change time is before anything the install does.
		"sleep 1",
		GuestBin+" internal guest install --user="+shq.Quote(user)+" --kind="+shq.Quote(kind)+" -- "+strings.Join(fs.Names(), " "),
		`w=$(find /home /root -xdev -cnewer "$m" 2>/dev/null | head -n 20)`,
		`if [ -n "$w" ]; then echo "`+LayerHomeWrite+` (a machine's home is the host's, mounted over it: feature scripts must not write there):" >&2; printf '  %s\n' $w >&2; exit 1; fi`,
		`echo "`+layerMark+`os-release $(base64 -w0 /etc/os-release 2>/dev/null || base64 -w0 /usr/lib/os-release)"`,
		`echo "`+layerMark+`applied $(base64 -w0 `+appliedFile+`)"`,
	)
	return strings.Join(lines, "\n") + "\n"
}

// LayerCleanup is what a vm layer's VM runs as root (sh -c) after
// LayerScript, before it powers off: its boot made what must be each
// machine's own, as a base disk does not have it (ssh host key,
// machine ID, random seed), and what of its own login is left (its key,
// its record of the machine, the journal of its boot). fstrim gives
// back to the layer's file what the install freed.
const LayerCleanup = `set -e
rm -f /etc/ssh/ssh_host_* /etc/ssh/authorized_keys/* ` + hostnameFile + ` ` + InfoFile + `
: > /etc/machine-id
rm -f /var/lib/dbus/machine-id
systemctl stop systemd-random-seed.service >/dev/null 2>&1 || true
rm -f /var/lib/systemd/random-seed
rm -rf /var/log/journal/* /var/tmp/vmchamp-layer.*
fstrim / >/dev/null 2>&1 || true
sync`

// LayerInfo is what LayerScript says of the layer it made: its distro
// (its os-release, guest.ParseOSRelease reads it) and the source each
// feature took.
type LayerInfo struct {
	OSRelease string
	Sources   map[string]string
}

// ParseLayerInfo reads LayerInfo from LayerScript's output.
func ParseLayerInfo(out string) (LayerInfo, error) {
	var li LayerInfo
	var osr, applied []byte
	for l := range strings.SplitSeq(out, "\n") {
		i := strings.Index(l, layerMark)
		if i < 0 {
			continue
		}
		k, v, _ := strings.Cut(strings.TrimSpace(l[i+len(layerMark):]), " ")
		b, err := base64.StdEncoding.DecodeString(v)
		if err != nil {
			return li, fmt.Errorf("the layer's %s: %w", k, err)
		}
		switch k {
		case "os-release":
			osr = b
		case "applied":
			applied = b
		}
	}
	if osr == nil || applied == nil {
		return li, fmt.Errorf("the layer build said nothing of what it made")
	}
	li.OSRelease = string(osr)
	var a struct {
		Features map[string]struct {
			Source string `json:"source"`
		} `json:"features"`
	}
	if err := json.Unmarshal(applied, &a); err != nil {
		return li, fmt.Errorf("the layer's %s: %w", appliedFile, err)
	}
	li.Sources = map[string]string{}
	for n, f := range a.Features {
		if f.Source != "" {
			li.Sources[n] = f.Source
		}
	}
	return li, nil
}

// TargetText is a layer's os-release text as it records it
// (LayerTargetLabel, a vm layer's record), ParseTargetText reads it
// back.
func TargetText(osRelease string) string {
	return base64.StdEncoding.EncodeToString([]byte(osRelease))
}

// ParseTargetText reads TargetText: the os-release text.
func ParseTargetText(s string) (string, bool) {
	b, err := base64.StdEncoding.DecodeString(s)
	return string(b), err == nil && len(b) > 0
}

// userFeaturesSetup is Setup's part that gives the machine the user's
// own features (UserFeatures): UserFeaturesDir anew, at every
// start, so vmchamp-info there lists them as the host has them now.
func userFeaturesSetup(fs map[string][]byte) []string {
	d := UserFeaturesDir
	lines := []string{"mkdir -p " + d, "rm -f " + d + "/*.toml"}
	for _, n := range slices.Sorted(maps.Keys(fs)) {
		lines = append(lines, "printf '%s' "+shq.Quote(base64.StdEncoding.EncodeToString(fs[n]))+" | base64 -d > "+
			shq.Quote(path.Join(d, n+".toml")))
	}
	return lines
}
