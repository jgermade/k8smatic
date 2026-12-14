package k3s

import (
	"errors"
	"net"
	"strings"
)

// ServerURL is the API server URL for a host.
func ServerURL(host string) string { return "https://" + net.JoinHostPort(host, "6443") }

// RewriteKubeconfig adapts the kubeconfig k3s writes on the host for use from
// another machine: the server becomes https://<host>:6443 and every "default"
// cluster/context/user name becomes name.
//
// It edits the fixed layout k3s generates line by line instead of parsing
// YAML, and fails if that layout is not recognized.
func RewriteKubeconfig(in, host, name string) (string, error) {
	if name == "" || strings.ContainsAny(name, " \t\n:\"'#") {
		return "", errors.New("invalid cluster name")
	}
	server := ServerURL(host)
	var out []string
	servers := 0
	for _, line := range strings.Split(in, "\n") {
		indent := line[:len(line)-len(strings.TrimLeft(line, " -"))]
		switch strings.TrimSpace(strings.TrimLeft(line, " -")) {
		case "server: https://127.0.0.1:6443":
			line = indent + "server: " + server
			servers++
		case "name: default":
			line = indent + "name: " + name
		case "cluster: default":
			line = indent + "cluster: " + name
		case "user: default":
			line = indent + "user: " + name
		case "current-context: default":
			line = indent + "current-context: " + name
		}
		out = append(out, line)
	}
	if servers != 1 {
		return "", errors.New("unexpected kubeconfig layout: expected one server https://127.0.0.1:6443")
	}
	return strings.Join(out, "\n"), nil
}
