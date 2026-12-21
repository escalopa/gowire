package version

import (
	"runtime/debug"
	"testing"
)

func TestResolve(t *testing.T) {
	t.Parallel()

	withMainVersion := func(v string) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Main: debug.Module{Version: v}}, true
		}
	}
	noBuildInfo := func() (*debug.BuildInfo, bool) { return nil, false }

	tests := []struct {
		name          string
		injected      string
		readBuildInfo func() (*debug.BuildInfo, bool)
		want          string
	}{
		{
			name:          "injected version wins",
			injected:      "v1.2.3",
			readBuildInfo: withMainVersion("v0.0.1"),
			want:          "v1.2.3",
		},
		{
			name:          "falls back to module version",
			readBuildInfo: withMainVersion("v0.4.0"),
			want:          "v0.4.0",
		},
		{
			name:          "empty module version is devel",
			readBuildInfo: withMainVersion(""),
			want:          devel,
		},
		{
			name:          "no build info is devel",
			readBuildInfo: noBuildInfo,
			want:          devel,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := resolve(tt.injected, tt.readBuildInfo); got != tt.want {
				t.Errorf("resolve() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGetIsNeverEmpty(t *testing.T) {
	t.Parallel()
	if Get() == "" {
		t.Fatal("Get() returned an empty string")
	}
}
