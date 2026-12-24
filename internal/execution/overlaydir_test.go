package execution

import (
	"sync"
	"testing"
)

func TestNewOverlayMutator_DirectoriesMadeAtOnceDiffer(t *testing.T) {
	t.Parallel()

	const n = 64

	var (
		wg    sync.WaitGroup
		start = make(chan struct{})
		made  = make([]*OverlayMutator, n)
	)

	for i := range made {
		wg.Go(func() {
			<-start

			om, err := NewOverlayMutator()
			if err != nil {
				t.Error(err)

				return
			}

			made[i] = om
		})
	}

	close(start)
	wg.Wait()

	seen := make(map[string]bool, n)

	for _, om := range made {
		if om == nil {
			continue
		}

		if seen[om.baseDir] {
			t.Errorf("two mutators share %s", om.baseDir)
		}

		seen[om.baseDir] = true
	}

	for _, om := range made {
		if om != nil {
			_ = om.Cleanup()
		}
	}
}
