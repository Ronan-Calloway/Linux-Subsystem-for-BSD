package hostagent

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/ronancalloway/bsdctl/internal/guestagent"
	"github.com/ronancalloway/bsdctl/internal/sshutil"
)

func (a *Agent) runPortForwardLoop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		// Prefer streaming from deployed bsd-guest-agent; fall back to sockstat polling over SSH.
		streamErr := a.streamGuestAgent(ctx)
		if ctx.Err() != nil {
			return
		}
		a.Logger.Printf("guest-agent stream unavailable (%v); falling back to sockstat SSH polling", streamErr)
		a.pollSockstatFallback(ctx, 15*time.Second)

		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (a *Agent) streamGuestAgent(ctx context.Context) error {
	opts := sshutil.DefaultOptions()
	args := sshutil.BaseArgs(a.Inst, a.Paths, opts)
	args = append(args, "-T", sshutil.Target(a.Inst), "/usr/local/bin/bsd-guest-agent --stream")
	cmd := exec.CommandContext(ctx, "ssh", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	a.setMode("guest-agent")
	scanErr := readStreamLines(stdout, func(ev guestagent.Event) {
		switch ev.Type {
		case "snapshot", "update":
			a.reconcilePorts(ev.Ports)
		case "error":
			a.setError(ev.Message)
		}
	})
	waitErr := cmd.Wait()
	if scanErr != nil {
		return scanErr
	}
	return waitErr
}

func (a *Agent) pollSockstatFallback(ctx context.Context, duration time.Duration) {
	a.setMode("sockstat-poll")
	deadline := time.Now().Add(duration)
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	for {
		out, err := sshutil.Output(ctx, a.Inst, a.Paths, "sockstat -4 -6 -l -P tcp")
		if err == nil {
			ports := guestagent.ParseSockstatOutput(out, a.IgnorePorts)
			a.reconcilePorts(ports)
		} else {
			a.setError(strings.TrimSpace(err.Error()))
		}
		if time.Now().After(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *Agent) reconcilePorts(curr []guestagent.PortInfo) {
	a.mu.Lock()
	a.guestP = append([]guestagent.PortInfo(nil), curr...)
	prev := make([]guestagent.PortInfo, 0, len(a.forwards))
	for _, f := range a.forwards {
		prev = append(prev, f.Info)
	}
	a.mu.Unlock()

	added, removed := guestagent.DiffPorts(prev, curr)
	for _, p := range removed {
		a.mu.Lock()
		fwd, exists := a.forwards[p.Port]
		if exists {
			delete(a.forwards, p.Port)
		}
		a.mu.Unlock()
		if exists {
			if err := sshutil.CancelPortAddr(a.Inst, a.Paths, fwd.HostPort, fwd.TargetAddr, fwd.GuestPort); err != nil {
				a.Logger.Printf("cancel forward %d: %v", fwd.HostPort, err)
			} else {
				a.Logger.Printf("closed port forward 127.0.0.1:%d", fwd.HostPort)
			}
		}
	}

	for _, p := range added {
		if a.IgnorePorts[p.Port] {
			continue
		}
		if (p.Port >= 6000 && p.Port <= 6063) || strings.HasPrefix(p.Process, "sshd") {
			continue
		}
		targetAddr := guestagent.TargetLoopbackAddress(p)
		if err := sshutil.ForwardPortAddr(a.Inst, a.Paths, p.Port, targetAddr, p.Port); err != nil {
			a.Logger.Printf("forward 127.0.0.1:%d -> %s:%d failed: %v", p.Port, targetAddr, p.Port, err)
			a.setError(err.Error())
			continue
		}
		a.mu.Lock()
		a.forwards[p.Port] = ForwardedPort{
			HostPort:   p.Port,
			GuestPort:  p.Port,
			TargetAddr: targetAddr,
			Info:       p,
		}
		a.mu.Unlock()
		a.Logger.Printf("forwarding 127.0.0.1:%d -> guest %s:%d (%s)", p.Port, targetAddr, p.Port, p.Process)
	}
}

func (a *Agent) cleanupForwards() {
	a.mu.Lock()
	snapshot := make([]ForwardedPort, 0, len(a.forwards))
	for _, f := range a.forwards {
		snapshot = append(snapshot, f)
	}
	a.forwards = make(map[int]ForwardedPort)
	a.mu.Unlock()

	for _, f := range snapshot {
		_ = sshutil.CancelPortAddr(a.Inst, a.Paths, f.HostPort, f.TargetAddr, f.GuestPort)
	}
}
