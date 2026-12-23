package meta

import (
	"runtime/debug"
	"testing"
)

func TestVersionSources(t *testing.T) {
	module := &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3"}}
	checkout := &debug.BuildInfo{
		Main: debug.Module{Version: "(devel)"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.modified", Value: "true"},
			{Key: "vcs.revision", Value: "0123456789abcdef"},
		},
	}
	for _, tt := range []struct {
		stamp string
		info  *debug.BuildInfo
		want  string
	}{
		{"v2.0.0-rc.1", module, "2.0.0-rc.1"},
		{"1.9.0", checkout, "1.9.0"},
		{"validation", nil, "validation"},
		{"", module, "1.2.3"},
		{"", checkout, "dev-0123456789ab-dirty"},
		{"", nil, "dev"},
		{"", &debug.BuildInfo{}, "dev"},
	} {
		if got := resolveVersion(tt.stamp, tt.info); got != tt.want {
			t.Errorf("resolveVersion(%q, %v) = %q, want %q", tt.stamp, tt.info, got, tt.want)
		}
	}
	if Version == "" || ServerText != ENName+" "+Version+"/"+Codename {
		t.Fatalf("inconsistent version %q and greeting %q", Version, ServerText)
	}
}
