package guest

import (
	"net"
	"os"
	"time"

	"golang.org/x/crypto/ssh/agent"
)

// sshAgentKeys are the names of the keys this session's ssh agent
// (SSH_AUTH_SOCK) offers, and whether there is one: in a machine with
// auth = ssh, the keys of vmchamp's agent the host gave it (each named
// after its key). A var for tests.
var sshAgentKeys = agentKeyNames

// agentKeyNames is sshAgentKeys' own.
func agentKeyNames() ([]string, bool) {
	sock := os.Getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return nil, false
	}
	c, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		return nil, false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	ks, err := agent.NewClient(c).List()
	if err != nil {
		return nil, false
	}
	names := []string{}
	for _, k := range ks {
		names = append(names, k.Comment)
	}
	return names, true
}
