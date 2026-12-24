//go:build windows

package main

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type fakeUpdateService struct {
	state                 svc.State
	exitCode              uint32
	startType             uint32
	stops, starts         int
	configErr, queryErr   error
	stopErr               error
	startErrors           []error
	stopStuck, startStuck bool
}

func (s *fakeUpdateService) Config() (mgr.Config, error) {
	return mgr.Config{StartType: s.startType}, s.configErr
}

func (s *fakeUpdateService) Query() (svc.Status, error) {
	return svc.Status{State: s.state, Win32ExitCode: s.exitCode}, s.queryErr
}

func (s *fakeUpdateService) Control(cmd svc.Cmd) (svc.Status, error) {
	if cmd != svc.Stop {
		panic("unexpected service control")
	}
	s.stops++
	if s.stopErr == nil {
		s.state = svc.Stopped
		if s.stopStuck {
			s.state = svc.StopPending
		}
	}
	return svc.Status{State: s.state}, s.stopErr
}

func (s *fakeUpdateService) Start(...string) error {
	s.starts++
	if len(s.startErrors) > 0 {
		err := s.startErrors[0]
		s.startErrors = s.startErrors[1:]
		return err
	}
	s.state = svc.Running
	if s.startStuck {
		s.state = svc.StartPending
	}
	return nil
}

func TestServiceUpdateRestoresStoppedService(t *testing.T) {
	failed := errors.New("payload failed")
	for _, tc := range []struct {
		name        string
		payloadErr  error
		startErrors []error
		wantStarts  int
		wantErr     error
	}{
		{"success", nil, nil, 1, nil},
		{"failed install", failed, nil, 1, nil},
		{"transient", nil, []error{windows.ERROR_SHARING_VIOLATION, windows.ERROR_SERVICE_DATABASE_LOCKED}, 3, nil},
		{"both fail", failed, []error{windows.ERROR_ACCESS_DENIED}, 1, windows.ERROR_ACCESS_DENIED},
		{"disabled", nil, []error{windows.ERROR_SERVICE_DISABLED}, 1, windows.ERROR_SERVICE_DISABLED},
		{"limited retries", nil, []error{windows.ERROR_SHARING_VIOLATION, windows.ERROR_SHARING_VIOLATION, windows.ERROR_SHARING_VIOLATION}, 3, windows.ERROR_SHARING_VIOLATION},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &fakeUpdateService{state: svc.Running, startType: mgr.StartAutomatic, startErrors: tc.startErrors}
				calls := 0
				err := replaceRunningService(s, func() error {
					calls++
					if s.state != svc.Stopped {
						t.Fatal("replacement before service stopped")
					}
					return tc.payloadErr
				})
				if calls != 1 || s.stops != 1 || s.starts != tc.wantStarts {
					t.Fatalf("calls=%d stops=%d starts=%d err=%v", calls, s.stops, s.starts, err)
				}
				if (tc.payloadErr != nil && !errors.Is(err, tc.payloadErr)) || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) ||
					(tc.payloadErr == nil && tc.wantErr == nil && err != nil) {
					t.Fatalf("unexpected error: %v", err)
				}
				if tc.wantErr == nil && s.state != svc.Running {
					t.Fatal("service did not recover")
				}
			})
		})
	}
}

func TestServiceUpdateLeavesUnavailableServiceAlone(t *testing.T) {
	for name, s := range map[string]*fakeUpdateService{
		"stopped":    {state: svc.Stopped, startType: mgr.StartAutomatic},
		"disabled":   {state: svc.Running, startType: mgr.StartDisabled},
		"manual":     {state: svc.Running, startType: mgr.StartManual},
		"removed":    {configErr: windows.ERROR_SERVICE_MARKED_FOR_DELETE},
		"query":      {startType: mgr.StartAutomatic, queryErr: windows.ERROR_ACCESS_DENIED},
		"stop":       {state: svc.Running, startType: mgr.StartAutomatic, stopErr: windows.ERROR_ACCESS_DENIED},
		"stop stuck": {state: svc.Running, startType: mgr.StartAutomatic, stopStuck: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				err := replaceRunningService(s, func() error {
					t.Fatal("should not replace service")
					return nil
				})
				if err == nil || s.starts != 0 {
					t.Fatalf("starts=%d err=%v", s.starts, err)
				}
			})
		})
	}
}

func TestServiceUpdateHonorsDisableDuringInstall(t *testing.T) {
	s := &fakeUpdateService{state: svc.Running, startType: mgr.StartAutomatic}
	err := replaceRunningService(s, func() error {
		s.startType = mgr.StartDisabled
		return nil
	})
	if err == nil || s.starts != 0 {
		t.Fatalf("starts=%d err=%v", s.starts, err)
	}
}

func TestRetryFailedServiceAtLaunch(t *testing.T) {
	for _, tc := range []struct {
		state           svc.State
		exit, startType uint32
		wantStarts      int
	}{
		{svc.Stopped, 1053, mgr.StartAutomatic, 1},
		{svc.Stopped, 0, mgr.StartAutomatic, 0},
		{svc.Stopped, 1053, mgr.StartDisabled, 0},
		{svc.Stopped, 1053, mgr.StartManual, 0},
		{svc.StopPending, 1053, mgr.StartAutomatic, 0},
		{svc.StartPending, 1053, mgr.StartAutomatic, 0},
	} {
		s := &fakeUpdateService{state: tc.state, exitCode: tc.exit, startType: tc.startType}
		err := retryFailedService(s)
		if s.starts != tc.wantStarts || s.stops != 0 || (tc.wantStarts > 0 && err != nil) {
			t.Fatalf("startup recovery %+v: starts=%d stops=%d err=%v", tc, s.starts, s.stops, err)
		}
	}
}

func TestOfflineUpgradePreservesUserChoice(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		service                     fakeUpdateService
		replacements, stops, starts int
		wantErr                     bool
	}{
		{"running", fakeUpdateService{state: svc.Running, startType: mgr.StartAutomatic}, 1, 1, 1, false},
		{"stopped cleanly", fakeUpdateService{state: svc.Stopped, startType: mgr.StartAutomatic}, 1, 0, 0, false},
		{"failed", fakeUpdateService{state: svc.Stopped, startType: mgr.StartAutomatic, exitCode: 1053}, 1, 0, 1, false},
		{"disabled", fakeUpdateService{state: svc.Stopped, startType: mgr.StartDisabled, exitCode: 1053}, 0, 0, 0, true},
		{"restarting", fakeUpdateService{state: svc.StartPending, startType: mgr.StartAutomatic}, 0, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.service
			replacements := 0
			err := refreshAutomaticService(&s, func() error {
				if s.state != svc.Stopped {
					t.Fatal("updating active service")
				}
				replacements++
				return nil
			})
			if (err != nil) != tc.wantErr || tc.replacements != replacements || tc.starts != s.starts || tc.stops != s.stops {
				t.Fatalf("replacements=%d starts=%d stops=%d err=%v", replacements, s.starts, s.stops, err)
			}
		})
	}
}

func TestOfflineUpgradeRetriesTransientFileLock(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		failure                error
		failures, wantAttempts int
	}{
		{"locked by old agent", windows.ERROR_SHARING_VIOLATION, 2, 3},
		{"still in use", windows.ERROR_USER_MAPPED_FILE, 20, 15},
		{"blocked by policy", windows.ERROR_ACCESS_DENIED, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &fakeUpdateService{state: svc.Running, startType: mgr.StartAutomatic}
				attempts := 0
				err := refreshAutomaticService(s, func() error {
					if s.state != svc.Stopped {
						t.Fatal("service still running")
					}
					attempts++
					if attempts <= tc.failures {
						return tc.failure
					}
					return nil
				})
				wantErr := tc.failures >= tc.wantAttempts
				if attempts != tc.wantAttempts || (err != nil) != wantErr ||
					s.starts != 1 || s.stops != 1 || s.state != svc.Running {
					t.Fatalf("attempts=%d starts=%d stops=%d error=%v", attempts, s.starts, s.stops, err)
				}
			})
		})
	}
}

func TestServiceInstallPreservesExistingOwner(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		repair                    bool
		owner                     string
		readErr                   error
		wantRegistration, wantErr bool
	}{
		{"installation raced with existing service", false, "", nil, false, true},
		{"existing owner even with another administrator", true, "S-1-5-21-1", nil, false, false},
		{"explicit legacy claim", true, "", nil, true, false},
		{"unreadable owner", true, "", windows.ERROR_ACCESS_DENIED, false, true},
		{"missing registry key", true, "", windows.ERROR_FILE_NOT_FOUND, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			register, err := repairNeedsOwner(tc.repair, func() (string, error) {
				if !tc.repair {
					t.Fatal("unexpected attempt to claim an existing installation")
				}
				return tc.owner, tc.readErr
			})
			if register != tc.wantRegistration || (err != nil) != tc.wantErr {
				t.Fatalf("register=%v err=%v", register, err)
			}
		})
	}
}

func TestServiceUpdateVerifiesSCMState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &fakeUpdateService{startStuck: true}
		start := time.Now()
		if err := startServiceAndWait(s, time.Second); err == nil || time.Since(start) != time.Second || s.starts != 1 {
			t.Fatalf("starts=%d elapsed=%s err=%v", s.starts, time.Since(start), err)
		}
		s = &fakeUpdateService{state: svc.Running, startErrors: []error{windows.ERROR_SERVICE_ALREADY_RUNNING}}
		if err := startServiceAndWait(s, time.Second); err != nil {
			t.Fatal(err)
		}
	})
}
