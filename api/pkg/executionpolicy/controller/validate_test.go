package controller

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRulesValidate(t *testing.T) {
	complete := Rules{WaitBudget: time.Millisecond, BackgroundBudget: 4 * time.Millisecond, MaxAge: 5 * time.Second}
	for _, tc := range []struct {
		name    string
		change  func(*Rules)
		wantErr string
	}{
		{"zero", func(r *Rules) { *r = Rules{} }, ""},
		{"complete", func(*Rules) {}, ""},
		{"complete with optional fields", func(r *Rules) {
			r.Cooldown, r.PriorityStep, r.TimeSliceStep = time.Second, 2, time.Millisecond
		}, ""},
		{"missing wait budget", func(r *Rules) { r.WaitBudget = 0 }, "rules.waitBudgetNs is required"},
		{"missing background budget", func(r *Rules) { r.BackgroundBudget = 0 }, "rules.backgroundBudgetNs is required"},
		{"missing max age", func(r *Rules) { r.MaxAge = 0 }, "rules.maxAgeNs is required"},
		{"only cooldown", func(r *Rules) { *r = Rules{Cooldown: time.Second} },
			"rules.waitBudgetNs is required; rules.backgroundBudgetNs is required; rules.maxAgeNs is required"},
		{"negative wait budget", func(r *Rules) { r.WaitBudget = -1 }, "rules.waitBudgetNs must be positive"},
		{"negative background budget", func(r *Rules) { r.BackgroundBudget = -1 }, "rules.backgroundBudgetNs must be positive"},
		{"negative max age", func(r *Rules) { r.MaxAge = -1 }, "rules.maxAgeNs must be positive"},
		{"negative cooldown", func(r *Rules) { r.Cooldown = -1 }, "rules.cooldownNs must not be negative"},
		{"negative priority step", func(r *Rules) { r.PriorityStep = -1 }, "rules.priorityStep must not be negative"},
		{"negative time slice step", func(r *Rules) { r.TimeSliceStep = -1 }, "rules.timeSliceStepNs must not be negative"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := complete
			tc.change(&rules)
			err := rules.Validate()
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			assert.EqualError(t, err, tc.wantErr)
		})
	}
}

func TestMeasureConfigValidate(t *testing.T) {
	const ratioRange = "measure.feederWaitRatioBudget must be in (0, 1]"
	for _, tc := range []struct {
		name    string
		cfg     MeasureConfig
		wantErr string
	}{
		{"zero", MeasureConfig{}, ""},
		{"complete", MeasureConfig{BackgroundBudget: time.Millisecond, FeederWaitRatioBudget: 0.4}, ""},
		{"ratio of 1", MeasureConfig{BackgroundBudget: time.Millisecond, FeederWaitRatioBudget: 1}, ""},
		{"missing background budget", MeasureConfig{FeederWaitRatioBudget: 0.4}, "measure.backgroundBudgetNs is required"},
		{"missing ratio", MeasureConfig{BackgroundBudget: time.Millisecond}, "measure.feederWaitRatioBudget is required"},
		{"two problems", MeasureConfig{BackgroundBudget: -1}, "measure.backgroundBudgetNs must be positive; measure.feederWaitRatioBudget is required"},
		{"negative background budget", MeasureConfig{BackgroundBudget: -1, FeederWaitRatioBudget: 0.4}, "measure.backgroundBudgetNs must be positive"},
		{"negative ratio", MeasureConfig{BackgroundBudget: time.Millisecond, FeederWaitRatioBudget: -0.1}, ratioRange},
		{"ratio above 1", MeasureConfig{BackgroundBudget: time.Millisecond, FeederWaitRatioBudget: 1.1}, ratioRange},
		{"ratio is NaN", MeasureConfig{BackgroundBudget: time.Millisecond, FeederWaitRatioBudget: math.NaN()}, ratioRange},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			assert.EqualError(t, err, tc.wantErr)
		})
	}
}
