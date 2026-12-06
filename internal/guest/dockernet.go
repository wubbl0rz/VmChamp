package guest

// DockerNet is where the feature docker (features/docker.toml) puts
// Docker's networks in the machine, its /etc/docker/daemon.json: docker0
// is 10.123.0.1/24, compose's networks /24s of it. Not one of Docker's
// defaults (172.17–172.31, 192.168), which would hide the host's networks
// there, nor Podman's, netd's, Kubernetes', CGNAT's or the clouds' usual
// ones. The host warns when one of its networks overlaps it.
const DockerNet = "10.123.0.0/16"
