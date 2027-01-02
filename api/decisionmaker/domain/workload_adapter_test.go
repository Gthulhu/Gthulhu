package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRoleHint(t *testing.T) {
	pod := AdapterPod{Annotations: map[string]string{
		RoleHintAnnotationPrefix + "one":      " decode ",
		RoleHintAnnotationPrefix + "combined": "prefill, decode,,prefill",
		RoleHintAnnotationPrefix + "blank":    " , ",
		RoleHintAnnotationPrefix:              "nobody",
	}}
	assert.Equal(t, []string{"decode"}, pod.RoleHint("one"))
	assert.Equal(t, []string{"prefill", "decode"}, pod.RoleHint("combined"))
	assert.Empty(t, pod.RoleHint("blank"))
	assert.Empty(t, pod.RoleHint("other"))
	assert.Empty(t, pod.RoleHint(""), "a thread in an unknown container has no hint")
}

func TestThreadRegistrationIdentifies(t *testing.T) {
	r := ThreadRegistration{TGID: 1, TID: 2, StartTime: 3}
	assert.True(t, r.Identifies(TaskIdentity{TGID: 1, TID: 2, Starttime: 3, Comm: "any"}))
	assert.False(t, r.Identifies(TaskIdentity{TGID: 9, TID: 2, Starttime: 3}))
	assert.False(t, r.Identifies(TaskIdentity{TGID: 1, TID: 9, Starttime: 3}))
	assert.False(t, r.Identifies(TaskIdentity{TGID: 1, TID: 2, Starttime: 9}), "the TID was reused")
}
