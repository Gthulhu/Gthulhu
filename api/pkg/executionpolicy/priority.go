package executionpolicy

const (
	// MinClassPriority is the strongest positive priority level in qumun.
	MinClassPriority = 1
	// MaxPreemptivePriority is the weakest preemptive priority level in qumun
	// (levels 1..9 can preempt strictly weaker running tasks).
	MaxPreemptivePriority = 9
	// MinVTimePriority is the strongest non-preemptive (vtime-discount) level
	// in qumun (levels 10..20 apply decreasing virtual-time reduction from 50%
	// down to 5%).
	MinVTimePriority = 10
	// MaxClassPriority is the weakest positive priority level in qumun.
	// Priority 0 means unboosted / off (weaker than 20).
	MaxClassPriority = 20
)

// PriorityStronger reports whether a grants strictly stronger scheduling
// preference than b in qumun: positive levels 1..20 are stronger than 0
// (unboosted), and among positive levels a lower number is stronger
// (1..9 preemptive, 10..20 decreasing virtual-time reduction).
func PriorityStronger(a, b int) bool {
	if a <= 0 {
		return false
	}
	if b <= 0 {
		return true
	}
	return a < b
}

// PriorityWeaker reports whether a grants strictly weaker scheduling
// preference than b in qumun (0 is weakest; among positive levels a higher
// number is weaker).
func PriorityWeaker(a, b int) bool {
	return PriorityStronger(b, a)
}

// IsPreemptivePriority reports whether p lies in qumun's preemptive band (1..9).
func IsPreemptivePriority(p int) bool {
	return p >= MinClassPriority && p <= MaxPreemptivePriority
}

// SamePriorityBand reports whether positive priorities a and b lie on the
// same side of qumun's 9/10 preemption boundary (both in 1..9 or both in 10..20).
func SamePriorityBand(a, b int) bool {
	return a >= MinClassPriority && a <= MaxClassPriority &&
		b >= MinClassPriority && b <= MaxClassPriority &&
		IsPreemptivePriority(a) == IsPreemptivePriority(b)
}
