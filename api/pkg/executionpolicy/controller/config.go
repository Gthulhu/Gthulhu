package controller

import (
	"time"

	policy "github.com/Gthulhu/api/pkg/executionpolicy"
)

// Config is the JSON form of one node's runtime controller config, sent by
// the Manager and received by the Decision Maker. Omitted Classes means
// the built-in class table; zero Rules leaves compiled plans static.
type Config struct {
	Classes map[policy.ExecutionClass]ClassParams `json:"classes,omitempty"`
	Rules   Rules                                 `json:"rules"`
	Measure MeasureConfig                         `json:"measure"`
}

// ClassParams is the JSON form of policy.ClassParams. Durations
// are integer nanoseconds. Omitted endpoints inherit the static value.
type ClassParams struct {
	Priority     int            `json:"priority"`
	MinPriority  *int           `json:"minPriority,omitempty"`
	MaxPriority  *int           `json:"maxPriority,omitempty"`
	AllowDeboost bool           `json:"allowDeboost,omitempty"`
	TimeSlice    time.Duration  `json:"timeSliceNs"`
	MinTimeSlice *time.Duration `json:"minTimeSliceNs,omitempty"`
	MaxTimeSlice *time.Duration `json:"maxTimeSliceNs,omitempty"`
	DeviceLocal  bool           `json:"deviceLocal,omitempty"`
}

// ClassTable converts Classes to the internal class table. Nil stays nil.
func (c Config) ClassTable() policy.ClassTable {
	if c.Classes == nil {
		return nil
	}
	table := make(policy.ClassTable, len(c.Classes))
	for name, p := range c.Classes {
		table[name] = policy.ClassParams{
			Priority:     p.Priority,
			MinPriority:  p.MinPriority,
			MaxPriority:  p.MaxPriority,
			AllowDeboost: p.AllowDeboost,
			TimeSlice:    p.TimeSlice,
			MinTimeSlice: p.MinTimeSlice,
			MaxTimeSlice: p.MaxTimeSlice,
			DeviceLocal:  p.DeviceLocal,
		}
	}
	return table
}

// FromClassTable is the inverse of Config.ClassTable. Nil stays nil.
func FromClassTable(table policy.ClassTable) map[policy.ExecutionClass]ClassParams {
	if table == nil {
		return nil
	}
	classes := make(map[policy.ExecutionClass]ClassParams, len(table))
	for name, p := range table {
		classes[name] = ClassParams{
			Priority:     p.Priority,
			MinPriority:  p.MinPriority,
			MaxPriority:  p.MaxPriority,
			AllowDeboost: p.AllowDeboost,
			TimeSlice:    p.TimeSlice,
			MinTimeSlice: p.MinTimeSlice,
			MaxTimeSlice: p.MaxTimeSlice,
			DeviceLocal:  p.DeviceLocal,
		}
	}
	return classes
}
