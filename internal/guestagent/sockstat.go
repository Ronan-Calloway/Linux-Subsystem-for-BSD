package guestagent

import (
	"sort"
	"strconv"
	"strings"
)

// ParseSockstatOutput parses FreeBSD `sockstat -4 -6 -l -P tcp` output into sorted PortInfo entries.
func ParseSockstatOutput(output string, ignorePorts map[int]bool) []PortInfo {
	seen := make(map[int]PortInfo)
	lines := strings.Split(output, "\n")

	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 7 {
			continue
		}
		if fields[0] == "USER" && fields[1] == "COMMAND" {
			continue
		}

		protoIdx := findProtoField(fields)
		if protoIdx < 3 || protoIdx+1 >= len(fields) {
			continue
		}

		proto := fields[protoIdx]
		localAddr := fields[protoIdx+1]
		pid, _ := strconv.Atoi(fields[protoIdx-2])
		proc := fields[protoIdx-3]

		addr, port, ok := parseHostPort(localAddr)
		if !ok || port <= 0 || port > 65535 {
			continue
		}
		if ignorePorts != nil && ignorePorts[port] {
			continue
		}

		// Deduplicate across tcp4/tcp6 listeners on the same port, preferring IPv4/wildcard entry.
		if existing, exists := seen[port]; exists {
			if existing.Proto == "tcp4" || existing.Proto == "tcp46" {
				continue
			}
		}
		seen[port] = PortInfo{
			Proto:   proto,
			Address: addr,
			Port:    port,
			Process: proc,
			PID:     pid,
		}
	}

	out := make([]PortInfo, 0, len(seen))
	for _, p := range seen {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}

func findProtoField(fields []string) int {
	for i := 3; i < len(fields)-1; i++ {
		switch fields[i] {
		case "tcp4", "tcp6", "tcp46", "tcp":
			return i
		}
	}
	return -1
}

func parseHostPort(localAddr string) (string, int, bool) {
	idx := strings.LastIndex(localAddr, ":")
	if idx < 0 || idx == len(localAddr)-1 {
		return "", 0, false
	}
	portStr := localAddr[idx+1:]
	if portStr == "*" {
		return "", 0, false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return "", 0, false
	}
	addr := localAddr[:idx]
	addr = strings.TrimPrefix(addr, "[")
	addr = strings.TrimSuffix(addr, "]")
	return addr, port, true
}

// DiffPorts computes newly opened and closed ports between two sorted snapshots.
func DiffPorts(prev, curr []PortInfo) (added, removed []PortInfo) {
	prevMap := make(map[int]PortInfo, len(prev))
	currMap := make(map[int]PortInfo, len(curr))
	for _, p := range prev {
		prevMap[p.Port] = p
	}
	for _, p := range curr {
		currMap[p.Port] = p
		if _, ok := prevMap[p.Port]; !ok {
			added = append(added, p)
		}
	}
	for _, p := range prev {
		if _, ok := currMap[p.Port]; !ok {
			removed = append(removed, p)
		}
	}
	sort.Slice(added, func(i, j int) bool { return added[i].Port < added[j].Port })
	sort.Slice(removed, func(i, j int) bool { return removed[i].Port < removed[j].Port })
	return added, removed
}

// TargetLoopbackAddress returns the guest destination IP for SSH local forwarding.
func TargetLoopbackAddress(p PortInfo) string {
	switch p.Address {
	case "", "*", "0.0.0.0", "::", "127.0.0.1", "::1":
		return "127.0.0.1"
	default:
		if strings.Contains(p.Address, ":") {
			// IPv6 non-loopback: fall back to loopback unless explicitly handled.
			return "127.0.0.1"
		}
		return p.Address
	}
}
