package execution

import (
	"testing"
	"time"
)

func TestDefaultWorkers_OnePerCPUThatMemoryHolds(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		cpus   int
		memory int64
		want   int
	}{
		{14, 48 << 30, 14},
		{64, 16 << 30, 16},
		{8, 512 << 20, 1},
		{8, 0, 8},
	} {
		if got := defaultWorkers(tt.cpus, tt.memory); got != tt.want {
			t.Errorf("defaultWorkers(%d, %d) = %d, want %d", tt.cpus, tt.memory, got, tt.want)
		}
	}
}

func TestMemoryGate_HoldsBackWhatDoesNotFit(t *testing.T) {
	t.Parallel()

	g := newMemoryGate(3 << 30)
	first := g.acquire(2 << 30)
	started := make(chan struct{})

	go func() {
		defer close(started)

		g.acquire(2 << 30)()
	}()

	select {
	case <-started:
		t.Fatal("a second process of 2 GiB started beside the first on 3 GiB")
	case <-time.After(20 * time.Millisecond):
	}

	first()
	<-started

	// More than there is, alone.
	g.acquire(8 << 30)()
}
