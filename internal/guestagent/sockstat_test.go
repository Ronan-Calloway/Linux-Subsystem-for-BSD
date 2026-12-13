package guestagent

import "testing"

func TestParseSockstatOutput(t *testing.T) {
	sample := `
USER     COMMAND    PID   FD  PROTO  LOCAL ADDRESS         FOREIGN ADDRESS
root     sshd       981   4   tcp4   *:22                  *:*
root     sshd       981   5   tcp6   *:22                  *:*
ronan    node       2100  19  tcp4   127.0.0.1:3000        *:*
ronan    node       2100  20  tcp6   ::1:3000              *:*
ronan    python3    2205  3   tcp46  *:8080                *:*
www      caddy      3300  8   tcp6   [fe80::1%vtnet0]:9000 *:*
ronan    vite       4100  9   tcp4   10.0.2.15:5173        *:*
`
	ignore := map[int]bool{22: true}
	got := ParseSockstatOutput(sample, ignore)
	if len(got) != 4 {
		t.Fatalf("expected 4 parsed ports, got %d: %+v", len(got), got)
	}

	if got[0].Port != 3000 || got[0].Proto != "tcp4" || got[0].Process != "node" {
		t.Errorf("unexpected first entry: %+v", got[0])
	}
	if got[1].Port != 5173 || got[1].Address != "10.0.2.15" {
		t.Errorf("unexpected second entry: %+v", got[1])
	}
	if got[2].Port != 8080 || got[2].Proto != "tcp46" {
		t.Errorf("unexpected third entry: %+v", got[2])
	}
	if got[3].Port != 9000 || got[3].Address != "fe80::1%vtnet0" {
		t.Errorf("unexpected fourth entry: %+v", got[3])
	}
}

func TestDiffPortsAndTargetAddr(t *testing.T) {
	prev := []PortInfo{{Port: 3000, Address: "127.0.0.1"}, {Port: 8000, Address: "*"}}
	curr := []PortInfo{{Port: 8000, Address: "*"}, {Port: 5173, Address: "10.0.2.15"}}

	added, removed := DiffPorts(prev, curr)
	if len(added) != 1 || added[0].Port != 5173 {
		t.Fatalf("unexpected added: %+v", added)
	}
	if len(removed) != 1 || removed[0].Port != 3000 {
		t.Fatalf("unexpected removed: %+v", removed)
	}

	if got := TargetLoopbackAddress(PortInfo{Address: "*"}); got != "127.0.0.1" {
		t.Errorf("expected 127.0.0.1 for wildcard, got %s", got)
	}
	if got := TargetLoopbackAddress(PortInfo{Address: "10.0.2.15"}); got != "10.0.2.15" {
		t.Errorf("expected 10.0.2.15, got %s", got)
	}
}
