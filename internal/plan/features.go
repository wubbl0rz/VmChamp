package plan

// Features (setting features=) are installed by the guest binary into a
// layer cached per base and feature set: an image on the base (LayerRepo)
// for containers, a qcow2 overlay on the base disk for vms. LayerScript
// builds it as root, on network internet, never the project's network mode.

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

// LayerRepo is the repository of the containers' feature layers, tagged by LayerKey.
const LayerRepo = "vmchamp-layer"

// LayerImage is the image of the layer key.
func LayerImage(key string) string { return LayerRepo + ":" + key }

// Labels of a container's layer image, checked by start before using it.
// A machine made from a layer has LayerLabel too.
const (
	LayerLabel        = "vmchamp.layer"
	LayerPrekeyLabel  = "vmchamp.layer-prekey"
	LayerBaseLabel    = "vmchamp.layer-base"
	LayerSourcesLabel = "vmchamp.layer-sources"
	LayerTargetLabel  = "vmchamp.layer-target"
)

// FeatureSet is a project's features, sorted by name, each once, with manifest hashes.
type FeatureSet []FeatureRef

// FeatureRef is one feature of a FeatureSet. Raw is a user feature's
// manifest (nil: built-in); Engine is guest.EngineVersion.
type FeatureRef struct {
	Name, Hash string
	Raw        []byte
	Engine     int
}

// PodmanStorageDir holds the podman feature's rootless storage per user, on
// the machine's own disk: the home is the host's (on virtiofs Podman's lchown fails).
const PodmanStorageDir = "/var/lib/vmchamp-podman"

// UserFeaturesDir is where a machine has the user's own features.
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

// text is fs as hashed into a key.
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

// LayerPrekey identifies the layer of fs on baseID before the sources are
// probed (LayerKey adds them).
func LayerPrekey(baseID string, fs FeatureSet) string {
	return Hash("layer rev " + strconv.Itoa(LayerRev) + "\nbase " + baseID + "\n" + fs.text())
}

// LayerRev is the revision of how a layer is made; a new one rebuilds layers.
const LayerRev = 5 // bump when how a feature layer is built changes

// LayerKey identifies a layer: its prekey plus the source each feature took,
// which changes when e.g. a vendor repository gains the release.
func LayerKey(prekey string, sources map[string]string) string {
	var b strings.Builder
	b.WriteString("prekey " + prekey + "\n")
	for _, n := range slices.Sorted(maps.Keys(sources)) {
		b.WriteString("source " + n + "=" + sources[n] + "\n")
	}
	return Hash(b.String())
}

// FreshLayerKey is the key of a layer rebuilt by start --recreate: vm layer
// dirs are named by machines' disks, so they cannot be replaced in place.
func FreshLayerKey(key, built string) string {
	return Hash("layer " + key + "\nfresh " + built + "\n")
}

// layerMark starts LayerScript's output lines for ParseLayerInfo.
const layerMark = "::vmchamp::layer "

// LayerHomeWrite starts LayerScript's error when features wrote under /home or /root.
const LayerHomeWrite = "vmchamp: the features wrote into /home or /root"

// LayerScript makes a layer of fs, run as root on the base, for a machine
// of kind (InfoKindVM, InfoKindContainer). It fails if the install wrote
// under /home or /root (by ctime, which unpacking cannot set back): a
// machine's home is the host's, mounted over it, so that would be hidden.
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
		// The time mark, outside the dirs it checks.
		"m=$(mktemp /var/tmp/vmchamp-layer.XXXXXX)",
		`trap 'rm -f "$m"' EXIT`,
		// So the mark's ctime is strictly before anything the install does.
		"sleep 1",
		GuestBin+" internal guest install --user="+shq.Quote(user)+" --kind="+shq.Quote(kind)+" -- "+strings.Join(fs.Names(), " "),
		`w=$(find /home /root -xdev -cnewer "$m" 2>/dev/null | head -n 20)`,
		`if [ -n "$w" ]; then echo "`+LayerHomeWrite+` (the home of a machine is the host's, mounted over it: feature scripts must not write there):" >&2; printf '  %s\n' $w >&2; exit 1; fi`,
		`echo "`+layerMark+`os-release $(base64 -w0 /etc/os-release 2>/dev/null || base64 -w0 /usr/lib/os-release)"`,
		`echo "`+layerMark+`applied $(base64 -w0 `+appliedFile+`)"`,
	)
	return strings.Join(lines, "\n") + "\n"
}

// LayerCleanup runs in a vm layer's VM before power off: it removes what
// must be each machine's own (host key, machine ID, random seed) and traces
// of the build's own boot and login.
const LayerCleanup = `set -e
rm -f /etc/ssh/ssh_host_* /etc/ssh/authorized_keys/* ` + hostnameFile + ` ` + InfoFile + `
: > /etc/machine-id
rm -f /var/lib/dbus/machine-id
systemctl stop systemd-random-seed.service >/dev/null 2>&1 || true
rm -f /var/lib/systemd/random-seed
rm -rf /var/log/journal/* /var/tmp/vmchamp-layer.*
fstrim / >/dev/null 2>&1 || true
sync`

// LayerInfo is what LayerScript reports: the layer's os-release and each feature's source.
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

// TargetText encodes a layer's os-release for LayerTargetLabel or a vm layer's record.
func TargetText(osRelease string) string {
	return base64.StdEncoding.EncodeToString([]byte(osRelease))
}

// ParseTargetText decodes TargetText.
func ParseTargetText(s string) (string, bool) {
	b, err := base64.StdEncoding.DecodeString(s)
	return string(b), err == nil && len(b) > 0
}

// userFeaturesSetup rewrites UserFeaturesDir at every start, so vmchamp-info
// lists the user's features as the host has them now.
func userFeaturesSetup(fs map[string][]byte) []string {
	d := UserFeaturesDir
	lines := []string{"mkdir -p " + d, "rm -f " + d + "/*.toml"}
	for _, n := range slices.Sorted(maps.Keys(fs)) {
		lines = append(lines, "printf '%s' "+shq.Quote(base64.StdEncoding.EncodeToString(fs[n]))+" | base64 -d > "+
			shq.Quote(path.Join(d, n+".toml")))
	}
	return lines
}
