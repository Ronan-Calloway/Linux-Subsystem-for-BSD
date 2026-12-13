// Package assets embeds static FreeBSD service scripts and provisioning templates.
package assets

import _ "embed"

// GuestAgentRCD is the FreeBSD rc.d script for bsd-guest-agent.
//
//go:embed rc.d/bsd_guest_agent
var GuestAgentRCD string
