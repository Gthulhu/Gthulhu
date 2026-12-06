package service

import (
	"context"
	"sync"
	"time"

	"github.com/Gthulhu/api/manager/domain"
)

const (
	// dmSyncTimeout bounds one Decision Maker push, including token
	// acquisition, so a node that accepts connections but never answers
	// cannot stall the others.
	dmSyncTimeout = 5 * time.Second
	// dmSyncWorkers bounds concurrent pushes.
	dmSyncWorkers = 8
)

// forEachDM calls fn for every Decision Maker with bounded concurrency and
// a per-call deadline derived from ctx.
func forEachDM(ctx context.Context, dms []*domain.DecisionMakerPod, timeout time.Duration, fn func(ctx context.Context, dm *domain.DecisionMakerPod)) {
	if len(dms) == 0 {
		return
	}
	work := make(chan *domain.DecisionMakerPod)
	var wg sync.WaitGroup
	for range min(dmSyncWorkers, len(dms)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for dm := range work {
				callCtx, cancel := context.WithTimeout(ctx, timeout)
				fn(callCtx, dm)
				cancel()
			}
		}()
	}
	for _, dm := range dms {
		work <- dm
	}
	close(work)
	wg.Wait()
}
