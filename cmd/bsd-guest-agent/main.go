// Command bsd-guest-agent runs inside FreeBSD and reports listening TCP ports to bsdctl hostagent.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ronancalloway/bsdctl/internal/guestagent"
)

func main() {
	interval := flag.Duration("interval", 1*time.Second, "poll interval for sockstat")
	socketPath := flag.String("socket", "/var/run/bsd-guest-agent.sock", "UNIX socket path in daemon mode")
	ignoreFlag := flag.String("ignore-ports", "22,47391", "comma-separated TCP ports to ignore")
	streamMode := flag.Bool("stream", false, "stream JSON events to stdout (used by bsdctl hostagent over SSH)")
	onceMode := flag.Bool("once", false, "print current listening ports JSON once and exit")
	flag.Parse()

	ignorePorts := parseIgnorePorts(*ignoreFlag)

	if *onceMode {
		ports, err := queryListeningPorts(ignorePorts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "sockstat error: %v\n", err)
			os.Exit(1)
		}
		ev := guestagent.Event{
			Type:      "snapshot",
			Timestamp: time.Now().UTC(),
			Ports:     ports,
		}
		_ = json.NewEncoder(os.Stdout).Encode(ev)
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if *streamMode {
		runStreamMode(ctx, *interval, ignorePorts)
		return
	}

	runDaemonMode(ctx, *socketPath, *interval, ignorePorts)
}

func parseIgnorePorts(s string) map[int]bool {
	out := make(map[int]bool)
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if p, err := strconv.Atoi(part); err == nil && p > 0 {
			out[p] = true
		}
	}
	return out
}

func queryListeningPorts(ignorePorts map[int]bool) ([]guestagent.PortInfo, error) {
	out, err := exec.Command("sockstat", "-4", "-6", "-l", "-P", "tcp").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return guestagent.ParseSockstatOutput(string(out), ignorePorts), nil
}

func runStreamMode(ctx context.Context, interval time.Duration, ignorePorts map[int]bool) {
	enc := json.NewEncoder(os.Stdout)
	var mu sync.Mutex
	emit := func(ev guestagent.Event) {
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(ev)
	}

	// Optional stdin command reader (timesync / ping).
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			var cmd guestagent.Command
			if err := json.Unmarshal(scanner.Bytes(), &cmd); err != nil {
				continue
			}
			if cmd.Type == "timesync" && cmd.UnixSec > 0 {
				t := time.Unix(cmd.UnixSec, 0).UTC()
				_ = exec.Command("date", "-u", t.Format("200601021504.05")).Run()
			}
		}
	}()

	var prev []guestagent.PortInfo
	first := true
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	poll := func() {
		curr, err := queryListeningPorts(ignorePorts)
		if err != nil {
			emit(guestagent.Event{
				Type:      "error",
				Timestamp: time.Now().UTC(),
				Message:   err.Error(),
			})
			return
		}
		if first {
			first = false
			prev = curr
			emit(guestagent.Event{
				Type:      "snapshot",
				Timestamp: time.Now().UTC(),
				Ports:     curr,
			})
			return
		}
		added, removed := guestagent.DiffPorts(prev, curr)
		if len(added) > 0 || len(removed) > 0 {
			emit(guestagent.Event{
				Type:      "update",
				Timestamp: time.Now().UTC(),
				Ports:     curr,
				Added:     added,
				Removed:   removed,
			})
		}
		prev = curr
	}

	poll()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			poll()
		}
	}
}

func runDaemonMode(ctx context.Context, socketPath string, interval time.Duration, ignorePorts map[int]bool) {
	_ = os.MkdirAll(filepath.Dir(socketPath), 0o755)
	_ = os.Remove(socketPath)
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen %s: %v\n", socketPath, err)
		os.Exit(1)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(socketPath)
	}()
	_ = os.Chmod(socketPath, 0o666)

	var (
		mu      sync.Mutex
		current []guestagent.PortInfo
		clients = make(map[net.Conn]struct{})
	)

	broadcast := func(ev guestagent.Event) {
		data, err := json.Marshal(ev)
		if err != nil {
			return
		}
		data = append(data, '\n')
		mu.Lock()
		defer mu.Unlock()
		for c := range clients {
			if _, err := c.Write(data); err != nil {
				_ = c.Close()
				delete(clients, c)
			}
		}
	}

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			snap, _ := json.Marshal(guestagent.Event{
				Type:      "snapshot",
				Timestamp: time.Now().UTC(),
				Ports:     append([]guestagent.PortInfo(nil), current...),
			})
			snap = append(snap, '\n')
			_, wErr := conn.Write(snap)
			if wErr == nil {
				clients[conn] = struct{}{}
			} else {
				_ = conn.Close()
			}
			mu.Unlock()
		}
	}()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var prev []guestagent.PortInfo
	first := true

	for {
		curr, err := queryListeningPorts(ignorePorts)
		if err == nil {
			mu.Lock()
			current = curr
			mu.Unlock()
			if first {
				first = false
				prev = curr
			} else {
				added, removed := guestagent.DiffPorts(prev, curr)
				if len(added) > 0 || len(removed) > 0 {
					broadcast(guestagent.Event{
						Type:      "update",
						Timestamp: time.Now().UTC(),
						Ports:     curr,
						Added:     added,
						Removed:   removed,
					})
				}
				prev = curr
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
