package domain

import (
	"fmt"
	dmdomain "github.com/Gthulhu/api/decisionmaker/domain"
	"github.com/Gthulhu/api/pkg/util"
	"go.mongodb.org/mongo-driver/v2/bson"
	"slices"
)

// DRASelector matches nodes whose DRA (resource.k8s.io) inventory, as
// published in ResourceSlice objects, exposes at least one matching device.
// This is inventory-level discovery: it does not mean a device is allocated
// to any workload (allocation lives in ResourceClaim status).
//
//   - Driver: the DRA driver that publishes the device (ResourceSlice
//     spec.driver), e.g. "gpu.nvidia.com".
//   - DeviceClass: the name of a cluster-scoped DeviceClass object. It is
//     resolved to the driver its CEL selectors require; other CEL terms are
//     not evaluated, so the match is a superset of the class.
//   - Attributes: device attribute key/value pairs. Keys may be qualified
//     ("gpu.nvidia.com/family") or bare ("family"); a bare key belongs to the
//     driver's domain. An empty value only requires the attribute to exist.
//
// When both Driver and DeviceClass are set they must agree.
type DRASelector struct {
	Driver      string          `bson:"driver,omitempty"`
	DeviceClass string          `bson:"deviceClass,omitempty"`
	Attributes  []LabelSelector `bson:"attributes,omitempty"`
}

// ValidateDRASelectors rejects a selector that names no driver, class or attribute. It would match
// every node with a DRA device, and it is also what remains of a driver-only selector when an
// outdated CRD drops the driver field.
func ValidateDRASelectors(selectors []DRASelector) error {
	for i, s := range selectors {
		if s.Driver == "" && s.DeviceClass == "" &&
			!slices.ContainsFunc(s.Attributes, func(a LabelSelector) bool { return a.Key != "" }) {
			return fmt.Errorf("draSelectors[%d]: %w", i, ErrEmptyDRASelector)
		}
	}
	return nil
}

// NodeSchedulingPolicy describes how to find processes that are not
// necessarily part of any Pod's container cgroup (kthreads, host daemons,
// etc.) on a set of matching nodes. Node matching is the AND of every
// selector type that is non-empty:
//   - NodeSelectors: node label selectors
//   - NodeNames: explicit node names
//   - DRASelectors: nodes whose DRA inventory (ResourceSlices) exposes a matching device
//
// Process matching happens by executable/comm name via CommandRegex - there
// is no Pod/K8sNamespace concept here.
type NodeSchedulingPolicy struct {
	BaseEntity    `bson:",inline"`
	Generation    int64           `bson:"generation,omitempty"`
	NodeSelectors []LabelSelector `bson:"nodeSelectors,omitempty"`
	NodeNames     []string        `bson:"nodeNames,omitempty"`
	DRASelectors  []DRASelector   `bson:"draSelectors,omitempty"`
	CommandRegex  string          `bson:"commandRegex,omitempty"`
	Priority      int             `bson:"priority,omitempty"`
	ExecutionTime int64           `bson:"executionTime,omitempty"`
}

// NodeSchedulingIntent is the per-node resolution of a NodeSchedulingPolicy,
// analogous to ScheduleIntent but keyed by NodeID + PolicyID since there is
// no Pod to key on.
type NodeSchedulingIntent struct {
	BaseEntity    `bson:",inline"`
	PolicyID      bson.ObjectID `bson:"policyID,omitempty"`
	Generation    int64         `bson:"generation,omitempty"`
	NodeID        string        `bson:"nodeID,omitempty"`
	CommandRegex  string        `bson:"commandRegex,omitempty"`
	Priority      int           `bson:"priority,omitempty"`
	ExecutionTime int64         `bson:"executionTime,omitempty"`
	State         IntentState   `bson:"state,omitempty"`
}

func NewNodeSchedulingIntent(policy *NodeSchedulingPolicy, node *Node) NodeSchedulingIntent {
	return NodeSchedulingIntent{
		BaseEntity:    NewBaseEntity(util.Ptr(policy.CreatorID), util.Ptr(policy.UpdaterID)),
		PolicyID:      policy.ID,
		Generation:    policy.Generation,
		NodeID:        node.Name,
		CommandRegex:  policy.CommandRegex,
		Priority:      policy.Priority,
		ExecutionTime: policy.ExecutionTime,
		State:         IntentStateInitialized,
	}
}

type NodeSchedulingPolicyPreview struct {
	Policy       *NodeSchedulingPolicy         `json:"-"`
	MatchedNodes []string                      `json:"matchedNodes"`
	MatchedTasks []dmdomain.TaskInfo           `json:"matchedTasks"`
	Conflicts    []dmdomain.NodePolicyConflict `json:"conflicts"`
	Warnings     []dmdomain.NodePolicyWarning  `json:"warnings"`
}
