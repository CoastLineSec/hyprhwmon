package collect

import (
	"testing"

	"github.com/godbus/dbus/v5"

	"github.com/CoastLineSec/hyprhwmon/internal/state"
)

func smartProps(values map[string]interface{}) map[string]dbus.Variant {
	props := make(map[string]dbus.Variant, len(values))
	for key, value := range values {
		props[key] = dbus.MakeVariant(value)
	}
	return props
}

func TestApplyAtaSmartRequiresValidUpdatedData(t *testing.T) {
	tests := []struct {
		name    string
		props   map[string]interface{}
		valid   bool
		source  string
		healthy *bool
		bad     *int64
	}{
		{
			name: "unsupported",
			props: map[string]interface{}{
				"SmartSupported": false,
				"SmartEnabled":   true,
				"SmartUpdated":   uint64(100),
				"SmartFailing":   false,
			},
			source: "unsupported",
		},
		{
			name: "disabled",
			props: map[string]interface{}{
				"SmartSupported": true,
				"SmartEnabled":   false,
				"SmartUpdated":   uint64(100),
				"SmartFailing":   false,
			},
			source: "udisks-basic",
		},
		{
			name: "never updated",
			props: map[string]interface{}{
				"SmartSupported": true,
				"SmartEnabled":   true,
				"SmartUpdated":   uint64(0),
				"SmartFailing":   false,
			},
			source: "udisks-basic",
		},
		{
			name: "healthy with unknown sectors",
			props: map[string]interface{}{
				"SmartSupported":     true,
				"SmartEnabled":       true,
				"SmartUpdated":       uint64(100),
				"SmartFailing":       false,
				"SmartNumBadSectors": int64(-1),
			},
			valid: true, source: "udisks-basic", healthy: boolPtr(true),
		},
		{
			name: "failing",
			props: map[string]interface{}{
				"SmartSupported":     true,
				"SmartEnabled":       true,
				"SmartUpdated":       uint64(100),
				"SmartFailing":       true,
				"SmartNumBadSectors": int64(7),
			},
			valid: true, source: "udisks-basic", healthy: boolPtr(false), bad: int64Ptr(7),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			drive := state.SmartDrive{}
			valid := applyAtaSmart(&drive, smartProps(test.props))
			if valid != test.valid {
				t.Fatalf("valid=%v, want %v", valid, test.valid)
			}
			if drive.Source != test.source {
				t.Errorf("source=%q, want %q", drive.Source, test.source)
			}
			assertOptionalBool(t, "healthy", drive.Healthy, test.healthy)
			assertOptionalInt64(t, "bad sectors", drive.BadSectors, test.bad)
		})
	}
}

func TestApplyNvmeSmartRequiresFreshData(t *testing.T) {
	stale := state.SmartDrive{}
	if applyNvmeSmart(&stale, smartProps(map[string]interface{}{
		"SmartUpdated":         uint64(0),
		"SmartCriticalWarning": []string{},
	})) {
		t.Fatal("never-updated NVMe data should be invalid")
	}
	if stale.Healthy != nil {
		t.Fatal("never-updated NVMe data should not report health")
	}

	healthy := state.SmartDrive{}
	if !applyNvmeSmart(&healthy, smartProps(map[string]interface{}{
		"SmartUpdated":         uint64(100),
		"SmartCriticalWarning": []string{},
	})) {
		t.Fatal("updated NVMe data should be valid")
	}
	assertOptionalBool(t, "healthy", healthy.Healthy, boolPtr(true))

	failing := state.SmartDrive{}
	if !applyNvmeSmart(&failing, smartProps(map[string]interface{}{
		"SmartUpdated":         uint64(100),
		"SmartCriticalWarning": []string{"degraded"},
	})) {
		t.Fatal("updated NVMe warning data should be valid")
	}
	assertOptionalBool(t, "healthy", failing.Healthy, boolPtr(false))
}

func boolPtr(value bool) *bool    { return &value }
func int64Ptr(value int64) *int64 { return &value }

func assertOptionalBool(t *testing.T, name string, got, want *bool) {
	t.Helper()
	if got == nil || want == nil {
		if got != nil || want != nil {
			t.Errorf("%s=%v, want %v", name, got, want)
		}
		return
	}
	if *got != *want {
		t.Errorf("%s=%v, want %v", name, *got, *want)
	}
}

func assertOptionalInt64(t *testing.T, name string, got, want *int64) {
	t.Helper()
	if got == nil || want == nil {
		if got != nil || want != nil {
			t.Errorf("%s=%v, want %v", name, got, want)
		}
		return
	}
	if *got != *want {
		t.Errorf("%s=%v, want %v", name, *got, *want)
	}
}
