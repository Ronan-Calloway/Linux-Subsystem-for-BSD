package hostagent

import "testing"

func TestComputeBalloonTargetMB(t *testing.T) {
	// Idle 8192 MiB guest: balloon=0, free=7270, inact=49 -> realUsed=873 -> +512 = 1385 -> round up 128 = 1408 MiB.
	got := computeBalloonTargetMB(8192, 0, 7270, 49)
	if got != 1408 {
		t.Fatalf("idle shrink: got %d, want 1408", got)
	}

	// Already shrunk idle guest (target=1408 => balloon=6784, free=486, inact=49 -> realUsed=873 -> desired=1408): stable.
	got = computeBalloonTargetMB(8192, 6784, 486, 49)
	if got != 1408 {
		t.Fatalf("stable idle: got %d, want 1408", got)
	}

	// Memory pressure (target=1408 => balloon=6784, free=200, inact=20): fast expand by at least 1024 -> 2432 rounded up to 2432.
	got = computeBalloonTargetMB(8192, 6784, 200, 20)
	if got < 2432 {
		t.Fatalf("memory pressure fast expand: got %d, want >= 2432", got)
	}

	// Clamp at maxMB.
	got = computeBalloonTargetMB(8192, 512, 100, 10)
	if got != 8192 {
		t.Fatalf("clamp max: got %d, want 8192", got)
	}

	// Clamp at minMB = 1024.
	got = computeBalloonTargetMB(8192, 0, 7900, 100)
	if got != 1024 {
		t.Fatalf("clamp min: got %d, want 1024", got)
	}
}

