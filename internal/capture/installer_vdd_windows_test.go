package capture

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
)

func TestVirtualDisplayDriverWarning(t *testing.T) {
	for input, want := range map[string]bool{
		"Parsec Virtual Display Adapter=0.45.0.0, NVIDIA GeForce RTX 5060 Ti=32.0.16.1656": true,
		"NVIDIA GeForce RTX 5060 Ti=32.0.16.1686":                                          false,
		"Other=32.0.16.1656":                       false,
		"NVIDIA GeForce RTX 5060 Ti=32.0.16.16560": false,
		"": false,
	} {
		if AffectedVirtualDisplayDriver(input) != want {
			t.Errorf("wrong driver warning for %q", input)
		}
	}
}

func TestInstallerVDDMissingOnly(t *testing.T) {
	failed := errors.New("failed")
	for _, tc := range []struct {
		name                              string
		checks                            []bool
		probeErr, downloadErr, installErr error
		ready                             bool
		want                              string
		wantErr                           bool
	}{
		{"already installed", []bool{false}, nil, nil, nil, false, "P", false},
		{"unavailable", []bool{false}, failed, nil, nil, false, "P", true},
		{"concurrent install", []bool{true, false}, nil, nil, nil, false, "PDP", false},
		{"offline or checksum failure", []bool{true}, nil, failed, nil, false, "PD", true},
		{"installer error", []bool{true, true}, nil, nil, failed, false, "PDPI", true},
		{"never registered", []bool{true, true}, nil, nil, nil, false, "PDPI", true},
		{"ready", []bool{true, true}, nil, nil, nil, true, "PDPI", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				var calls, src string
				index := 0
				err := provisionVDD(t.Context(), dir, func() (bool, error) {
					calls += "P"
					index++
					return tc.checks[index-1], tc.probeErr
				}, func(_ context.Context, path string) error {
					calls += "D"
					src = path
					if filepath.Dir(filepath.Dir(src)) != dir {
						t.Fatal("staging outside service directory")
					}
					return tc.downloadErr
				}, func(_ context.Context, path string) error {
					calls += "I"
					if src != path || src == "" {
						t.Fatal("unexpected installer path")
					}
					return tc.installErr
				}, func() (bool, string) { return tc.ready, "test" })
				if calls != tc.want || (err != nil) != tc.wantErr {
					t.Fatalf("calls=%s err=%v", calls, err)
				}
			})
			if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
				t.Errorf("staging cleanup %v %v", left, err)
			}
		})
	}
}
