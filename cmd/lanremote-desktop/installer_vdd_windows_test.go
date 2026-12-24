package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestInstallerVDDServiceOrder(t *testing.T) {
	failed := errors.New("failed")
	for _, tc := range []struct {
		action                string
		serviceErr, driverErr error
		want                  string
	}{
		{"--install-default-service", nil, nil, "install driver"},
		{"--refresh-installed-service", nil, nil, "refresh driver"},
		{"--keep-installed-service", nil, nil, "driver"},
		{"--refresh-installed-service", failed, nil, "refresh "},
		{"--install-default-service", nil, failed, "install driver"},
	} {
		var calls string
		err := runInstallerWithVDD([]string{tc.action},
			func() error { calls += "install "; return tc.serviceErr },
			func() error { calls += "refresh "; return tc.serviceErr },
			func() error { calls += "driver"; return tc.driverErr })
		if calls != tc.want || errors.Is(err, errInstallerVDD) != (tc.driverErr != nil) ||
			errors.Is(err, failed) != (tc.serviceErr != nil || tc.driverErr != nil) {
			t.Fatalf("%s: calls=%q err=%v", tc.action, calls, err)
		}
	}
	for _, args := range [][]string{nil, {"--install-default-service", "extra"}, {"--other"}} {
		if err := runInstallerWithVDD(args, nil, nil, nil); err == nil {
			t.Fatalf("unexpected acceptance of %q", args)
		}
	}
}

func TestHeadlessRecoveryRequiresExplicitCurrentConsent(t *testing.T) {
	for _, enable := range []bool{true, false} {
		for _, response := range []string{"decline", "accept", "timeout", "denied"} {
			ctx, cancel := context.WithCancel(t.Context())
			writes := 0
			changed, err := askRecoveryChange(ctx, enable, func(text string) bool {
				if enable {
					for _, required := range []string{"联网下载", "616.56", "空闲", "黑屏", "中断", "关闭"} {
						if !strings.Contains(text, required) {
							t.Fatalf("missing disclosure %q", required)
						}
					}
				} else if !strings.Contains(text, "是否关闭") {
					t.Fatal("missing disable confirmation")
				}
				if response == "timeout" {
					cancel()
				}
				return response != "decline"
			}, func(value bool) error {
				writes++
				if value != enable {
					t.Fatal("wrong setting")
				}
				if response == "denied" {
					return errors.New("not elevated")
				}
				return nil
			})
			cancel()
			if changed != (response == "accept") || (err != nil) != (response == "timeout" || response == "denied") ||
				(writes == 1) != (response == "accept" || response == "denied") {
				t.Fatalf("%v %s: changed=%v writes=%d err=%v", enable, response, changed, writes, err)
			}
		}
	}
}
