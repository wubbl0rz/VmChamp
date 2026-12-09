package guest

// DockerNet is the docker feature's address pool in the machine
// (daemon.json). Not Docker's defaults (172.17-31, 192.168), which would
// hide the host's networks, nor Podman's, netd's, Kubernetes', CGNAT's or
// the clouds' usual ranges. The host warns on overlap.
const DockerNet = "10.123.0.0/16"
