package engine

// Ping in a container machine needs unprivileged ICMP sockets (no setuid or
// cap_net_raw on ping, no CAP_NET_RAW for the user), so
// net.ipv4.ping_group_range must include the user's group. It is per network
// namespace and /proc/sys is read-only in the machine, so it is set through
// HostConfig.Sysctls (Podman's default "0 0" allows only root).
//
// The kernel maps the range's ends through the writer's user namespace and
// compares host gids. In rootless Podman's keep-id namespace the user's gid
// maps to itself and 0 up to subgids above it, so "0 N" would leave the
// user's group out: keepIDGroups picks the groups with the lowest and highest
// host gid. Docker with userns-remap keeps its default (root only).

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

// allGroups is pingGroupsSysctl's value for every group.
const (
	pingGroupsSysctl = "net.ipv4.ping_group_range"
	allGroups        = "0 2147483647"
)

// idMap is a range of a user namespace's ID map, as in Podman's /libpod/info.
type idMap struct {
	ContainerID int64 `json:"container_id"`
	HostID      int64 `json:"host_id"`
	Size        int64 `json:"size"`
}

// pingGroups is the ping_group_range for cli's machines, "" for the engine's default.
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

// keepIDGroups is the ping_group_range covering all groups of a keep-id
// namespace over Podman's gid map gids: from the group with the lowest host
// gid to the one with the highest. If that range is inverted, only the
// user's own group; "" if gids is empty.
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
	// group maps intermediate gid i to the machine's gid under keep-id.
	group := func(i int64) int64 {
		switch {
		case i == 0:
			return own
		case i <= own:
			return i - 1
		}
		return i
	}
	// Host gids are linear between these, so the extremes are among them.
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

// hostID maps id through m to the host's id.
func hostID(m []idMap, id int64) (int64, bool) {
	for _, r := range m {
		if id >= r.ContainerID && id < r.ContainerID+r.Size {
			return r.HostID + id - r.ContainerID, true
		}
	}
	return 0, false
}

// engineHTTP is a client and unversioned base URL for raw requests to cli's
// engine that go-dockerclient cannot make (libpod API, PidsLimit update).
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

// podmanGIDMap asks libpod for the gid map of Podman's user namespace.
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

// usernsRemapped tells whether SecurityOptions show Docker's userns-remap.
func usernsRemapped(opts []string) bool {
	for _, o := range opts {
		if strings.Contains(o, "name=userns") {
			return true
		}
	}
	return false
}
