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

// The vllm_shaped fixtures are synthetic. They follow the threads described in
// #214, to check that the contract covers that run before the real capture and
// adapter exist.
func TestVLLMShapedReplay(t *testing.T) {
	adapter := service.NewFixtureWorkloadAdapter("vllm-shaped", nil)
	adaptertest.ReplayDir(t, adapter, "testdata/workload_adapters/vllm_shaped")
}
