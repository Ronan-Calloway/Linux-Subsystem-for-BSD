package hostagent

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ronancalloway/bsdctl/internal/qemu"
	"github.com/ronancalloway/bsdctl/internal/sshutil"
)

const (
	balloonMinMB          = 1024
	balloonHeadroomMB     = 512
	balloonLowFreeMB      = 384
	balloonFastExpandStep = 1024
	balloonStepMB         = 128
	balloonHysteresisMB   = 256
)

// computeBalloonTargetMB computes the desired QEMU guest memory allocation in MiB.
// It shrinks idle memory down to realUsedMB + headroom while rapidly expanding on pressure.
func computeBalloonTargetMB(maxMB, currentBalloonMB, freeMB, inactMB int) int {
	if maxMB <= balloonMinMB {
		return maxMB
	}
	if currentBalloonMB < 0 {
		currentBalloonMB = 0
	}
	if currentBalloonMB > maxMB {
		currentBalloonMB = maxMB
	}
	currentTargetMB := maxMB - currentBalloonMB

	realUsedMB := currentTargetMB - freeMB - inactMB
	if realUsedMB < 0 {
		realUsedMB = 0
	}

	var desired int
	if freeMB < balloonLowFreeMB {
		desired = currentTargetMB + balloonFastExpandStep
		if desired < realUsedMB+balloonHeadroomMB {
			desired = realUsedMB + balloonHeadroomMB
		}
	} else {
		desired = realUsedMB + balloonHeadroomMB
	}

	// Round up to nearest balloonStepMB.
	desired = ((desired + balloonStepMB - 1) / balloonStepMB) * balloonStepMB
	if desired < balloonMinMB {
		desired = balloonMinMB
	}
	if desired > maxMB {
		desired = maxMB
	}

	diff := desired - currentTargetMB
	if diff < 0 {
		diff = -diff
	}
	if diff < balloonHysteresisMB && freeMB >= balloonLowFreeMB {
		return currentTargetMB
	}
	return desired
}

func (a *Agent) runBalloonLoop(ctx context.Context) {
	maxMB := a.Inst.MemoryMB
	if maxMB <= balloonMinMB {
		return
	}

	select {
	case <-ctx.Done():
		return
	case <-time.After(3 * time.Second):
	}

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		a.reconcileBalloon(ctx, maxMB)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *Agent) reconcileBalloon(ctx context.Context, maxMB int) {
	qCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	out, err := sshutil.Output(qCtx, a.Inst, a.Paths,
		"sysctl -n hw.pagesize vm.stats.vm.v_free_count vm.stats.vm.v_inactive_count dev.vtballoon.0.current")
	if err != nil {
		return
	}

	lines := strings.Fields(out)
	if len(lines) < 4 {
		return
	}
	pageSize, err1 := strconv.ParseInt(lines[0], 10, 64)
	freePages, err2 := strconv.ParseInt(lines[1], 10, 64)
	inactPages, err3 := strconv.ParseInt(lines[2], 10, 64)
	balloonPages, err4 := strconv.ParseInt(lines[3], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || pageSize <= 0 {
		return
	}

	const mib = 1024 * 1024
	freeMB := int((freePages * pageSize) / mib)
	inactMB := int((inactPages * pageSize) / mib)
	// dev.vtballoon.0.current is reported in 4096-byte VirtIO balloon pages.
	currentBalloonMB := int((balloonPages * 4096) / mib)

	currentTargetMB := maxMB - currentBalloonMB
	desiredMB := computeBalloonTargetMB(maxMB, currentBalloonMB, freeMB, inactMB)
	if desiredMB == currentTargetMB {
		return
	}

	if _, err := qemu.SendMonitorCommand(a.Paths.MonitorSock, fmt.Sprintf("balloon %d", desiredMB), 2*time.Second); err != nil {
		a.Logger.Printf("balloon %d failed: %v", desiredMB, err)
		return
	}
	a.Logger.Printf("balloon target %d MiB (was %d MiB; guest free=%d MiB, inact=%d MiB)",
		desiredMB, currentTargetMB, freeMB, inactMB)
}

