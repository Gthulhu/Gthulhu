package executionpolicy

import (
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// ValidateClassTable checks that an admin-supplied class table stays inside
// the global bounds.
func ValidateClassTable(classes ClassTable) error {
	if len(classes) == 0 {
		return errors.New("class table is empty")
	}
	var errs []error
	for name, p := range classes {
		if msgs := validation.IsDNS1123Label(string(name)); len(msgs) > 0 {
			errs = append(errs, fmt.Errorf("class table: invalid class name %q: %v", name, msgs))
		}
		if p.Priority < 0 || p.Priority > MaxClassPriority {
			errs = append(errs, fmt.Errorf("class %q: priority %d outside [0, %d]", name, p.Priority, MaxClassPriority))
		}
		if p.TimeSlice <= 0 || p.TimeSlice > MaxClassTimeSlice {
			errs = append(errs, fmt.Errorf("class %q: time slice %s outside (0, %s]", name, p.TimeSlice, MaxClassTimeSlice))
		}
		if bounds := p.bounds(); bounds != nil && !bounds.ValidFor(p.Priority, p.TimeSlice) {
			switch {
			case p.Priority > 0 && bounds.MinPriority == 0:
				errs = append(errs, fmt.Errorf("class %q: minPriority 0 is not allowed; set allowDeboost to permit stepping off to priority 0", name))
			case p.Priority > 0 &&
				bounds.MinPriority >= MinClassPriority &&
				bounds.MinPriority <= bounds.MaxPriority &&
				bounds.MaxPriority <= MaxClassPriority &&
				!SamePriorityBand(bounds.MinPriority, bounds.MaxPriority):
				errs = append(errs, fmt.Errorf("class %q: controller priority bounds [%d, %d] must not cross the preemption boundary (%d..%d vs %d..%d)",
					name, bounds.MinPriority, bounds.MaxPriority, MinClassPriority, MaxPreemptivePriority, MinVTimePriority, MaxClassPriority))
			default:
				errs = append(errs, fmt.Errorf("class %q: invalid controller bounds %+v for priority %d and time slice %s", name, *bounds, p.Priority, p.TimeSlice))
			}
		}
	}
	return errors.Join(errs...)
}

// Validate checks a policy against the API rules and the admin-owned class
// table. All problems are reported together.
func Validate(policy *DRAExecutionPolicy, classes ClassTable) error {
	if policy == nil {
		return errors.New("policy is nil")
	}
	var errs []error
	add := func(field, format string, args ...interface{}) {
		errs = append(errs, fmt.Errorf("%s: %s", field, fmt.Sprintf(format, args...)))
	}

	if policy.APIVersion != "" && policy.APIVersion != APIVersion {
		add("apiVersion", "must be %q", APIVersion)
	}
	if policy.Kind != "" && policy.Kind != Kind {
		add("kind", "must be %q", Kind)
	}
	if policy.Name == "" {
		add("metadata.name", "required")
	}
	spec := policy.Spec

	if len(spec.WorkloadSelector.MatchLabels) == 0 && len(spec.WorkloadSelector.MatchExpressions) == 0 {
		add("spec.workloadSelector", "must not be empty")
	} else if _, err := metav1.LabelSelectorAsSelector(&spec.WorkloadSelector); err != nil {
		add("spec.workloadSelector", "%v", err)
	}

	if len(spec.ResourceClaims) == 0 {
		add("spec.resourceClaims", "at least one claim is required")
	}
	seenClaims := make(map[string]bool)
	for i, name := range spec.ResourceClaims {
		field := fmt.Sprintf("spec.resourceClaims[%d]", i)
		if msgs := validation.IsDNS1123Label(name); len(msgs) > 0 {
			add(field, "%q is not a valid claim reference name: %v", name, msgs)
		}
		if seenClaims[name] {
			add(field, "duplicate claim %q", name)
		}
		seenClaims[name] = true
	}

	if len(spec.TaskRoles) == 0 {
		add("spec.taskRoles", "at least one task role is required")
	}
	seenRoles := make(map[string]bool)
	seenRegistered := make(map[string]bool)
	for i, role := range spec.TaskRoles {
		field := fmt.Sprintf("spec.taskRoles[%d]", i)
		if role.Name == "" {
			add(field+".name", "required")
		} else if seenRoles[role.Name] {
			add(field+".name", "duplicate role %q", role.Name)
		}
		seenRoles[role.Name] = true
		if role.Selector.RegisteredRole == "" {
			add(field+".selector.registeredRole", "required")
		} else if seenRegistered[role.Selector.RegisteredRole] {
			// Two roles on one registered role would be an ambiguous
			// conflict; reject it instead of resolving it silently.
			add(field+".selector.registeredRole", "%q is already used by another role", role.Selector.RegisteredRole)
		}
		seenRegistered[role.Selector.RegisteredRole] = true
		if role.ExecutionClass == "" {
			add(field+".executionClass", "required")
		} else if _, ok := classes[role.ExecutionClass]; !ok {
			add(field+".executionClass", "%q is not a permitted execution class", role.ExecutionClass)
		}
	}

	if d := spec.Safety.MaxBoostDuration; d != nil {
		if d.Duration <= 0 || d.Duration > MaxBoostDurationLimit {
			add("spec.safety.maxBoostDuration", "%s outside (0, %s]", d.Duration, MaxBoostDurationLimit)
		}
	}
	if f := spec.Safety.Fallback; f != "" && f != FallbackDefaultScheduler {
		add("spec.safety.fallback", "unsupported fallback %q (supported: %q)", f, FallbackDefaultScheduler)
	}

	return errors.Join(errs...)
}
