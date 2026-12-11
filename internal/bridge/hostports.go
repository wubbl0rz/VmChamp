package bridge

import (
	"fmt"
	"strconv"
	"strings"
)

// The host side of a forward: which host ports a machine may take, and
// the URL the host's browser opens one at.

// keptPort is a host port, or a range of them, that no machine may
// take for a forward: a well-known service on the host's localhost. A
// machine listening there (one that is down now, or starts later)
// would get its clients' passwords, tokens and data (audit B3).
type keptPort struct {
	from, to int
	what     string
}

// KeptPorts are the host ports a forward may not take (documented in the
// vmchamp-forward help and docs/dev/host-trust.md): their clients connect
// on localhost without asking (databases, queues, engine and cluster APIs,
// local AI servers, debuggers, proxies, X11, VNC, Jupyter). Podman's API
// is a unix socket only. Common web dev ports (3000, 5173, 8000, 8080, …)
// stay free: forwarding to them is what vmchamp-forward is for.
var KeptPorts = []keptPort{
	{1080, 1080, "SOCKS proxy"},
	{1234, 1234, "LM Studio"},
	{1433, 1433, "SQL Server"},
	{1521, 1521, "Oracle"},
	{2181, 2181, "ZooKeeper"},
	{2345, 2345, "the Go debugger (delve)"},
	{2375, 2377, "the Docker API"},
	{2379, 2380, "etcd"},
	{3128, 3128, "an HTTP proxy (squid)"},
	{3306, 3306, "MySQL"},
	{4222, 4222, "NATS"},
	{5005, 5005, "the Java debugger (JDWP)"},
	{5432, 5432, "PostgreSQL"},
	{5672, 5672, "RabbitMQ"},
	{5678, 5678, "the Python debugger (debugpy)"},
	{5900, 5909, "VNC"},
	{5984, 5984, "CouchDB"},
	{6000, 6063, "X11 displays (ssh -X)"},
	{6379, 6379, "Redis"},
	{6443, 6443, "the Kubernetes API"},
	{7474, 7474, "Neo4j"},
	{7687, 7687, "Neo4j"},
	{8001, 8001, "kubectl proxy"},
	{8086, 8086, "InfluxDB"},
	{8118, 8118, "an HTTP proxy (privoxy)"},
	{8123, 8123, "ClickHouse"},
	{8200, 8200, "Vault"},
	{8500, 8500, "Consul"},
	{8888, 8888, "Jupyter"}, // its token is in every URL
	{9000, 9000, "ClickHouse, MinIO, php-fpm"},
	{9042, 9042, "Cassandra"},
	{9050, 9051, "Tor"},
	{9092, 9092, "Kafka"},
	{9150, 9150, "Tor"},
	{9200, 9200, "Elasticsearch"},
	{9222, 9222, "a browser's remote debugging"},
	{9229, 9229, "the Node.js inspector"},
	{9300, 9300, "Elasticsearch"},
	{10250, 10250, "the kubelet"},
	{11211, 11211, "memcached"},
	{11434, 11434, "Ollama"},
	{15672, 15672, "RabbitMQ"},
	{26257, 26257, "CockroachDB"},
	{27017, 27019, "MongoDB"},
	{33060, 33060, "MySQL"},
}

// keptFor is the service host port is kept for, "" if a forward may
// take it.
func keptFor(port int) string {
	for _, k := range KeptPorts {
		if port >= k.from && port <= k.to {
			return k.what
		}
	}
	return ""
}

// KeptPortsText lists KeptPorts for a help text in two columns, each
// line indented two spaces: a port (or range) and its service without
// a leading "the", "a" or "an", as
//
//	1080  SOCKS proxy                 8086  InfluxDB
//	2375-2377 Docker API              9000  ClickHouse, MinIO, php-fpm
//
// Ports are in order down the first column, then the second.
func KeptPortsText() string {
	width := 0 // of the single ports, for the names to line up
	for _, k := range KeptPorts {
		if k.from == k.to {
			width = max(width, len(strconv.Itoa(k.from)))
		}
	}
	cells := make([]string, len(KeptPorts))
	for i, k := range KeptPorts {
		port := strconv.Itoa(k.from)
		if k.to != k.from {
			port += "-" + strconv.Itoa(k.to)
		}
		what := k.what
		for _, a := range []string{"the ", "a ", "an "} {
			what = strings.TrimPrefix(what, a)
		}
		cells[i] = fmt.Sprintf("%-*s %s", width, port, what)
	}
	rows := (len(cells) + 1) / 2
	left := 0
	for _, c := range cells[:rows] {
		left = max(left, len(c))
	}
	lines := make([]string, rows)
	for i := range lines {
		lines[i] = "  " + cells[i]
		if j := rows + i; j < len(cells) {
			lines[i] = fmt.Sprintf("  %-*s   %s", left, cells[i], cells[j])
		}
	}
	return strings.Join(lines, "\n")
}

// LocalHost is the host name a forward of the machine name is opened at
// in the host's browser: "<name>.localhost". Browsers resolve every
// *.localhost to the loopback, but it is an origin and a cookie host of
// its own: the machine's pages get no cookie the browser holds for
// localhost (other apps on the host), and host services that trust the
// origin localhost do not trust them (audit B2). The name is made a DNS
// label: lower case, [a-z0-9-], no hyphen at either end, at most 63
// bytes; "vmchamp" if nothing is left.
func LocalHost(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	label := b.String()
	if len(label) > 63 {
		label = label[:63]
	}
	label = strings.Trim(label, "-")
	if label == "" {
		label = "vmchamp"
	}
	return label + ".localhost"
}

// ForwardURL is the URL host port hostPort of the machine name's
// forward is opened at: http://<name>.localhost:<hostPort> (LocalHost).
func ForwardURL(name string, hostPort int) string {
	return fmt.Sprintf("http://%s:%d", LocalHost(name), hostPort)
}
