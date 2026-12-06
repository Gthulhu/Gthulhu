package service

import (
	"sort"
	"sync"
)

// maxApprovalsPerNode bounds remembered fingerprints per node; the oldest
// are forgotten first.
const maxApprovalsPerNode = 1024

// planApprovals remembers, per node, the execution-plan fingerprints the
// Manager returned through preview. They are pushed with each node's policy
// set so that a restarted Decision Maker (which forgets its own preview
// history) still applies plans that were previewed, and only those.
type planApprovals struct {
	mu     sync.Mutex
	byNode map[string][]string
}

// add and forNode are nil-safe: a Service built without approvals (tests,
// partial wiring) simply remembers nothing.
func (a *planApprovals) add(node string, fingerprints ...string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.byNode == nil {
		a.byNode = make(map[string][]string)
	}
	list := a.byNode[node]
	for _, fp := range fingerprints {
		dup := false
		for _, existing := range list {
			if existing == fp {
				dup = true
				break
			}
		}
		if !dup {
			list = append(list, fp)
		}
	}
	if len(list) > maxApprovalsPerNode {
		list = list[len(list)-maxApprovalsPerNode:]
	}
	a.byNode[node] = list
}

func (a *planApprovals) forNode(node string) []string {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	list := append([]string(nil), a.byNode[node]...)
	sort.Strings(list)
	return list
}
