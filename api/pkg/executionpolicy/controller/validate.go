package controller

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// ValidateSettings checks rules and measure and reports the problems of both.
func ValidateSettings(rules Rules, measure MeasureConfig) error {
	return joinErrors(rules.Validate(), measure.Validate())
}

// Validate accepts zero Rules, which turn the controller off, and complete
// Rules. Step treats anything else as static without an error, so callers
// must check first. All problems are reported together.
func (r Rules) Validate() error {
	if r == (Rules{}) || r.valid() {
		return nil
	}
	err := joinErrors(
		requirePositive("rules.waitBudgetNs", r.WaitBudget),
		requirePositive("rules.backgroundBudgetNs", r.BackgroundBudget),
		requirePositive("rules.maxAgeNs", r.MaxAge),
		rejectNegative("rules.cooldownNs", int64(r.Cooldown)),
		rejectNegative("rules.priorityStep", int64(r.PriorityStep)),
		rejectNegative("rules.timeSliceStepNs", int64(r.TimeSliceStep)),
	)
	if err == nil {
		// valid() has a condition that is not listed above.
		return errors.New("rules are invalid")
	}
	return err
}

// Validate accepts a zero MeasureConfig and one that Measure can use. All
// problems are reported together.
func (c MeasureConfig) Validate() error {
	if c == (MeasureConfig{}) {
		return nil
	}
	var ratioErr error
	if c.FeederWaitRatioBudget == 0 {
		ratioErr = errors.New("measure.feederWaitRatioBudget is required")
	} else if !(c.FeederWaitRatioBudget > 0 && c.FeederWaitRatioBudget <= 1) { // also true for NaN
		ratioErr = errors.New("measure.feederWaitRatioBudget must be in (0, 1]")
	}
	return joinErrors(requirePositive("measure.backgroundBudgetNs", c.BackgroundBudget), ratioErr)
}

// joinErrors is errors.Join with the messages on one line, because they end
// up in a JSON error string.
func joinErrors(errs ...error) error {
	err := errors.Join(errs...)
	if err == nil {
		return nil
	}
	return errors.New(strings.ReplaceAll(err.Error(), "\n", "; "))
}

func requirePositive(field string, d time.Duration) error {
	if d == 0 {
		return fmt.Errorf("%s is required", field)
	}
	if d < 0 {
		return fmt.Errorf("%s must be positive", field)
	}
	return nil
}

func rejectNegative(field string, n int64) error {
	if n < 0 {
		return fmt.Errorf("%s must not be negative", field)
	}
	return nil
}
