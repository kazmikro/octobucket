package source

import (
	"net"
	"strings"

	"octobucket/backend/internal/rpc"
)

// Problems of the address of a server, for the kinds that reach one by a
// host name and a port (field errors; params of portInvalid: min and max).
const (
	ProblemHostRequired = "hostRequired"
	ProblemHostInvalid  = "hostInvalid"
	ProblemPortInvalid  = "portInvalid"
)

// The ports a TCP server can listen on.
const (
	MinPort = 1
	MaxPort = 65535
)

// NormalizeHost trims a host name or IP address and drops the brackets of an
// IPv6 address. A host with a scheme, user, port or path is a problem of
// field, and so is none.
func NormalizeHost(field, host string) (string, error) {
	host = strings.TrimSpace(host)
	switch {
	case host == "":
		return "", rpc.Problemf(field, ProblemHostRequired, "server is required")
	case !validHost(host):
		return host, rpc.Problemf(field, ProblemHostInvalid,
			"enter a host name or IP address without a scheme, port or path")
	}
	return strings.Trim(host, "[]"), nil
}

// validHost accepts a host name, an IPv4 address or an IPv6 address (in
// brackets or not), and nothing with a scheme, port or path.
func validHost(h string) bool {
	if strings.ContainsAny(h, "/ @\\") {
		return false
	}
	if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
		return true
	}
	return !strings.Contains(h, ":") && !strings.ContainsAny(h, "[]")
}

// CheckPort reports a port outside MinPort to MaxPort as a problem of field.
func CheckPort(field string, port int) error {
	if port >= MinPort && port <= MaxPort {
		return nil
	}
	return rpc.Problemf(field, ProblemPortInvalid, "port must be %d to %d", MinPort, MaxPort).
		WithParams(map[string]any{"min": MinPort, "max": MaxPort})
}
