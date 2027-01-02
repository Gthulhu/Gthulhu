package service_test

import (
	"testing"

	"github.com/Gthulhu/api/decisionmaker/service"
	"github.com/Gthulhu/api/decisionmaker/service/adaptertest"
)

func TestFixtureWorkloadAdapterReplay(t *testing.T) {
	adapter := service.NewFixtureWorkloadAdapter("fixture", []service.CommRule{{Comm: "engine", Role: "decode"}})
	adaptertest.ReplayDir(t, adapter, "testdata/workload_adapters")
}
