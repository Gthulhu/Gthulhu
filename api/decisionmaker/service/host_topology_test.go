package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestParseCPUList(t *testing.T) {
	cpus, err := parseCPUList("0-3,8,10-11\n")
	require.NoError(t, err)
	assert.Equal(t, []int{0, 1, 2, 3, 8, 10, 11}, cpus)

	cpus, err = parseCPUList("")
	require.NoError(t, err)
	assert.NotNil(t, cpus)
	assert.Empty(t, cpus)

	for _, bad := range []string{"a", "3-1", "1-", "1,,2"} {
		_, err := parseCPUList(bad)
		assert.Error(t, err, bad)
	}
}

func TestReadEffectiveCPUs(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "kubepods/pod1/ctr/cpuset.cpus.effective"), "2-3\n")
	writeFile(t, filepath.Join(root, "cpuset/kubepods/pod2/ctr/cpuset.effective_cpus"), "4\n")

	cpus, err := readEffectiveCPUs(root, "/kubepods/pod1/ctr")
	require.NoError(t, err)
	assert.Equal(t, []int{2, 3}, cpus, "cgroup v2")

	cpus, err = readEffectiveCPUs(root, "/kubepods/pod2/ctr")
	require.NoError(t, err)
	assert.Equal(t, []int{4}, cpus, "cgroup v1 cpuset hierarchy")

	for _, bad := range []string{"", "relative", "/../../outside/ns", "/kubepods/missing"} {
		_, err := readEffectiveCPUs(root, bad)
		assert.Error(t, err, bad)
	}
}

func TestReadCPUToNUMA(t *testing.T) {
	sys := t.TempDir()
	writeFile(t, filepath.Join(sys, "devices/system/node/node0/cpulist"), "0-1\n")
	writeFile(t, filepath.Join(sys, "devices/system/node/node1/cpulist"), "2-3\n")
	writeFile(t, filepath.Join(sys, "devices/system/node/possible"), "0-1\n") // not a node dir

	topo, err := readCPUToNUMA(sys)
	require.NoError(t, err)
	assert.Equal(t, map[int]int{0: 0, 1: 0, 2: 1, 3: 1}, topo)

	_, err = readCPUToNUMA(t.TempDir())
	assert.Error(t, err)
}
