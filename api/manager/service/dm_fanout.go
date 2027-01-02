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
	workers := min(dmSyncWorkers, len(dms))
	callTimeout := timeout
	// If the parent deadline cannot fit one full timeout per worker batch,
	// share the remaining budget across the batches so later healthy nodes
	// still get a usable deadline instead of an already-expired context.
	if deadline, ok := ctx.Deadline(); ok {
		batches := (len(dms) + workers - 1) / workers
		if batches > 1 {
			if budget := time.Until(deadline); budget > 0 {
				if perBatch := budget / time.Duration(batches); perBatch < callTimeout {
					callTimeout = perBatch
				}
			}
		}
	}
	work := make(chan *domain.DecisionMakerPod)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for dm := range work {
				callCtx, cancel := context.WithTimeout(ctx, callTimeout)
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
