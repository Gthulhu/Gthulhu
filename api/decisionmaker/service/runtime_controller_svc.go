package service

import (
	"errors"
	"reflect"

	"github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/Gthulhu/api/pkg/executionpolicy/controller"
)

// ApplyRuntimeController applies cfg unless it equals the last applied
// config. The Manager re-sends its config so a restarted Decision Maker
// recovers it, and ConfigureRuntimeController drops compiled plans and
// controller history, so a repeated config must not reach it. A rejected
// config leaves the previous one active.
func (svc *Service) ApplyRuntimeController(cfg RuntimeControllerConfig) error {
	svc.runtimeControllerMu.Lock()
	defer svc.runtimeControllerMu.Unlock()

	if svc.runtimeController != nil && reflect.DeepEqual(*svc.runtimeController, cfg) {
		return nil
	}
	if err := controller.ValidateSettings(cfg.Rules, cfg.Measure); err != nil {
		return err
	}
	// Without measure thresholds the controller gets no signals, so it would
	// look enabled but keep every plan static.
	if cfg.Rules != (controller.Rules{}) && cfg.Measure == (controller.MeasureConfig{}) {
		return errors.New("measure is required when rules are set")
	}
	if err := svc.ConfigureRuntimeController(cfg); err != nil {
		return err
	}
	cfg.Classes = cloneClassTable(cfg.Classes)
	svc.runtimeController = &cfg
	return nil
}

// RuntimeController returns a detached copy of the config this node runs
// with. Without an applied config, or when it omits Classes, the classes are
// the built-in ones, matching activeClasses.
func (svc *Service) RuntimeController() RuntimeControllerConfig {
	svc.runtimeControllerMu.RLock()
	defer svc.runtimeControllerMu.RUnlock()

	var cfg RuntimeControllerConfig
	if svc.runtimeController != nil {
		cfg = *svc.runtimeController
	}
	if cfg.Classes == nil {
		cfg.Classes = executionpolicy.DefaultClasses()
	} else {
		cfg.Classes = cloneClassTable(cfg.Classes)
	}
	return cfg
}
