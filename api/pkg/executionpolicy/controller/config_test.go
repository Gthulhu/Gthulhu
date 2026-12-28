package controller

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	policy "github.com/Gthulhu/api/pkg/executionpolicy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ptr[T any](v T) *T { return &v }

func TestConfigDecodesEveryClassField(t *testing.T) {
	const body = `{"classes":{"latency-critical":{
		"priority":12,"minPriority":10,"maxPriority":14,"allowDeboost":true,
		"timeSliceNs":2000000,"minTimeSliceNs":1000000,"maxTimeSliceNs":4000000,
		"deviceLocal":true}}}`
	want := policy.ClassTable{policy.ClassLatencyCritical: {
		Priority: 12, MinPriority: ptr(10), MaxPriority: ptr(14), AllowDeboost: true,
		TimeSlice: 2 * time.Millisecond, MinTimeSlice: ptr(time.Millisecond), MaxTimeSlice: ptr(4 * time.Millisecond),
		DeviceLocal: true,
	}}

	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(body), &cfg))
	assert.Equal(t, want, cfg.ClassTable())
	assert.Equal(t, want, Config{Classes: FromClassTable(want)}.ClassTable())
}

// Nil means "use the default classes"; an empty table is invalid and must
// reach validation instead of turning into the defaults.
func TestClassTableKeepsNilAndEmptyApart(t *testing.T) {
	assert.Nil(t, Config{}.ClassTable())
	assert.Nil(t, FromClassTable(nil))

	empty := Config{Classes: map[policy.ExecutionClass]ClassParams{}}.ClassTable()
	assert.NotNil(t, empty)
	assert.Empty(t, empty)
}

// Catches a field added to only one of the two structs.
func TestClassParamsMatchesInternalFields(t *testing.T) {
	wire, internal := reflect.TypeFor[ClassParams](), reflect.TypeFor[policy.ClassParams]()
	require.Equal(t, internal.NumField(), wire.NumField())
	for i := range internal.NumField() {
		f, ok := wire.FieldByName(internal.Field(i).Name)
		require.True(t, ok, internal.Field(i).Name)
		assert.Equal(t, internal.Field(i).Type, f.Type)
	}
}

// Fills every field by reflection, so a field missing from either conversion
// is caught without updating this test.
func TestClassTableConversionsKeepEveryField(t *testing.T) {
	var params policy.ClassParams
	fields := reflect.ValueOf(&params).Elem()
	for i := range fields.NumField() {
		f := fields.Field(i)
		if f.Kind() == reflect.Pointer {
			f.Set(reflect.New(f.Type().Elem()))
			f = f.Elem()
		}
		switch f.Kind() {
		case reflect.Int, reflect.Int64:
			f.SetInt(int64(i + 1))
		case reflect.Bool:
			f.SetBool(true)
		default:
			t.Fatalf("set a non-zero %s for field %s", f.Kind(), fields.Type().Field(i).Name)
		}
	}
	want := policy.ClassTable{"example": params}
	assert.Equal(t, want, Config{Classes: FromClassTable(want)}.ClassTable())
}
