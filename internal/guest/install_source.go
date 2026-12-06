package guest

// A feature's sources (Feature.Sources): the first one that has the
// running release, found by its Probe URL, e.g. Docker's own repository
// where Docker publishes this release, else the distro's own package.
// A probe asks the network, so a feature installed before keeps the
// source it was installed from (AppliedFile) as long as its manifest is
// the same: a second run asks nothing.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"
)

// errNotPublished is a probe's 404: the source does not have this
// release.
var errNotPublished = errors.New("not published")

// probeURL asks for u (HEAD); nil if it is there, errNotPublished on a
// 404, another error for anything else. A var for tests.
var probeURL = func(u string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
	if err != nil {
		return err
	}
	resp, err := httpClient().Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusNotFound:
		return errNotPublished
	}
	return fmt.Errorf("%s: %s", u, resp.Status)
}

// httpClient goes through the environment's proxy if it names one,
// else straight out: in network mode filtered the host must be on the
// network rules (netd lets it through by name).
func httpClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyFromEnvironment
	return &http.Client{Transport: tr}
}

// expandVars puts t's values into s: $codename, $version_id, $major,
// $arch.
func expandVars(s string, t Target) string {
	major, _, _ := strings.Cut(t.VersionID, ".")
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if arch == "" {
		arch = runtime.GOARCH
	}
	return strings.NewReplacer("$codename", t.Codename, "$version_id", t.VersionID, "$major", major, "$arch", arch).Replace(s)
}

// chooseSource is the source of f on t among srcs: the one f was
// installed from (same manifest), else the first whose probe finds it.
func chooseSource(f *Feature, srcs []Source, t Target, applied Applied) (Source, error) {
	if ap, ok := applied.Features[f.Name]; ok && ap.Hash == f.Hash && ap.Source != "" {
		for _, s := range srcs {
			if s.Name == ap.Source {
				return s, nil
			}
		}
	}
	var tried []string
	for _, s := range srcs {
		if s.Probe == "" {
			return s, nil
		}
		u := expandVars(s.Probe, t)
		err := probeURL(u)
		if err == nil {
			return s, nil
		}
		if !errors.Is(err, errNotPublished) {
			host, _, _ := strings.Cut(strings.TrimPrefix(u, "https://"), "/")
			hint := ""
			if t.Network == "filtered" {
				hint = fmt.Sprintf("; network mode filtered: the network rules must allow %s (on the host: vmchamp filter)", host)
			}
			return Source{}, fmt.Errorf("%s: cannot tell whether %s has %s (%v)%s", f.Name, s.Name, t, err, hint)
		}
		tried = append(tried, s.Name)
	}
	return Source{}, fmt.Errorf("%s: none of its sources has %s (%s)", f.Name, t, strings.Join(tried, ", "))
}
