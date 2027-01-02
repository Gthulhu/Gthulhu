package k8sadapter

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHintAnnotations(t *testing.T) {
	assert.Equal(t, map[string]string{
		"role.scheduling.gthulhu.io/worker": "decode",
		"scheduling.gthulhu.io/other":       "x",
	}, hintAnnotations(map[string]string{
		"role.scheduling.gthulhu.io/worker":                "decode",
		"scheduling.gthulhu.io/other":                      "x",
		"kubectl.kubernetes.io/last-applied-configuration": "{}",
		"evilscheduling.gthulhu.io/worker":                 "x",
		"scheduling.gthulhu.io.example.com/worker":         "x",
		"scheduling.gthulhu.io":                            "x",
	}))
	assert.Nil(t, hintAnnotations(map[string]string{"a": "b"}))
}
