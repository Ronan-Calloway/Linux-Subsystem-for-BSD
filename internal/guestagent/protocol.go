// Package guestagent defines the host<->guest protocol and FreeBSD sockstat parser.
package guestagent

import "time"

// PortInfo represents a listening TCP socket inside the FreeBSD guest.
type PortInfo struct {
	Proto   string `json:"proto"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	Process string `json:"process"`
	PID     int    `json:"pid"`
}

// Event is emitted as newline-delimited JSON by bsd-guest-agent.
type Event struct {
	Type      string     `json:"type"` // snapshot | update | error
	Timestamp time.Time  `json:"timestamp"`
	Ports     []PortInfo `json:"ports,omitempty"`
	Added     []PortInfo `json:"added,omitempty"`
	Removed   []PortInfo `json:"removed,omitempty"`
	Message   string     `json:"message,omitempty"`
}

// Command is an optional newline-delimited JSON control message sent from host to guest agent.
type Command struct {
	Type    string `json:"type"` // timesync | ping
	UnixSec int64  `json:"unixSec,omitempty"`
}
