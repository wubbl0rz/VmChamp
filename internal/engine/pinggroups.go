package engine

// Ping in a container machine: ping (iputils) has neither setuid nor
// cap_net_raw on Debian and Fedora and the machine user has no
// CAP_NET_RAW anyway, so it needs an unprivileged ICMP echo socket, which
// net.ipv4.ping_group_range must allow for the user's group. That sysctl
// is the network namespace's: the container's own one (NetworkMode none,
// netd's tap0 in it), set by the engine as it creates it. Docker's default
// allows every group, Podman's ("0 0") only root; a machine's
// /proc/sys is read-only, so the image's /etc/sysctl.d cannot widen it.
// So every container machine gets it from its HostConfig.Sysctls.
//
// The kernel maps the range's ends through the writer's user namespace
// (refusing an end not mapped there) and compares the host's gids: in a
// user namespace the range is that of the host's gids between those of
// its ends. Rootless Podman's machines run in a keep-id user namespace,
// where the user's gid is itself and 0 up are the user's subgids: "0 N"
// would leave out the user's own group (host gid 1000 is below the
// subgids), so their range goes from the group whose host gid is lowest
// to the one whose is highest (keepIDGroups). Docker with userns-remap
// gets none (its default too: root only).

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	docker "github.com/fsouza/go-dockerclient"
)

// pingGroupsSysctl is the sysctl; allGroups its value for every group.
const (
	pingGroupsSysctl = "net.ipv4.ping_group_range"
	allGroups        = "0 2147483647"
)

// idMap is a range of a user namespace's ID map, as Podman's
// /libpod/info has them.
type idMap struct {
	ContainerID int64 `json:"container_id"`
	HostID      int64 `json:"host_id"`
	Size        int64 `json:"size"`
}

// pingGroups is the ping_group_range for the machines of the engine cli
// of kind k, "" for the engine's default.
func pingGroups(ctx context.Context, cli *docker.Client, k engineKind) (string, error) {
	switch {
	case k.usernsRemap:
		return "", nil
	case k.podman && k.rootless:
		gids, err := podmanGIDMap(ctx, cli)
		if err != nil {
			return "", err
		}
		return keepIDGroups(gids), nil
	}
	return allGroups, nil
}

// keepIDGroups is the ping_group_range of all groups in a keep-id user
// namespace of a rootless Podman whose own user namespace maps the
// groups gids: there the service user's gid (that of the intermediate
// 0) is itself, the groups below it are the intermediate 1 up, those
// above it themselves, up to the count of gids. The range is between
// the groups of the lowest and the highest host gid (the kernel compares
// host gids); if the lowest is the higher group (no such range: the
// user's gid above the others, its host gid below theirs), only the
// user's group. "" if gids is empty.
func keepIDGroups(gids []idMap) string {
	var n, own int64
	for _, m := range gids {
		n += m.Size
		if m.ContainerID == 0 {
			own = m.HostID
		}
	}
	if n == 0 {
		return ""
	}
	// The machine's group of intermediate i.
	group := func(i int64) int64 {
		switch {
		case i == 0:
			return own
		case i <= own:
			return i - 1
		}
		return i
	}
	// The host gids are linear between these: the ends of each range of
	// gids and where keep-id splits them.
	var cands []int64
	for _, m := range gids {
		cands = append(cands, m.ContainerID, m.ContainerID+m.Size-1)
	}
	cands = append(cands, own, own+1)
	lo, hi := int64(-1), int64(-1)
	var loHost, hiHost int64
	for _, i := range cands {
		h, ok := hostID(gids, i)
		if !ok {
			continue
		}
		if lo < 0 || h < loHost {
			lo, loHost = group(i), h
		}
		if hi < 0 || h > hiHost {
			hi, hiHost = group(i), h
		}
	}
	if lo < 0 || lo > hi {
		lo, hi = own, own
	}
	return strconv.FormatInt(lo, 10) + " " + strconv.FormatInt(hi, 10)
}

// hostID is the host's id of id in a user namespace of the map m.
func hostID(m []idMap, id int64) (int64, bool) {
	for _, r := range m {
		if id >= r.ContainerID && id < r.ContainerID+r.Size {
			return r.HostID + id - r.ContainerID, true
		}
	}
	return 0, false
}

// engineHTTP is a client for raw requests to cli's engine and the base
// URL of its API (no version: the engine's own), for what
// go-dockerclient does not ask (Podman's own API, an update with
// PidsLimit).
func engineHTTP(cli *docker.Client) (hc *http.Client, base string, err error) {
	u, err := url.Parse(cli.Endpoint())
	if err != nil {
		return nil, "", err
	}
	switch u.Scheme {
	case "unix":
		path := u.Path
		hc = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		}}}
		return hc, "http://engine", nil
	case "tcp", "http", "https":
		scheme := "http"
		if cli.TLSConfig != nil || u.Scheme == "https" {
			scheme = "https"
		}
		return cli.HTTPClient, scheme + "://" + u.Host, nil
	}
	return nil, "", fmt.Errorf("engine %s: no API over HTTP there", cli.Endpoint())
}

// podmanGIDMap asks Podman's own API (libpod) for the group map of its
// user namespace.
func podmanGIDMap(ctx context.Context, cli *docker.Client) ([]idMap, error) {
	hc, base, err := engineHTTP(cli)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v4.0.0/libpod/info", nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("asking Podman for its ID maps: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("asking Podman for its ID maps: %s", resp.Status)
	}
	var info struct {
		Host struct {
			IDMappings struct {
				GIDMap []idMap `json:"gidmap"`
			} `json:"idMappings"`
		} `json:"host"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, fmt.Errorf("reading Podman's ID maps: %w", err)
	}
	return info.Host.IDMappings.GIDMap, nil
}

// usernsRemapped tells whether the engine's SecurityOptions say it
// remaps root (Docker's userns-remap).
func usernsRemapped(opts []string) bool {
	for _, o := range opts {
		if strings.Contains(o, "name=userns") {
			return true
		}
	}
	return false
}
