//go:build windows

package capture

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func nvidiaTestTable(rows ...string) string {
	return "| Processes:                                                                    |\r\n" +
		"|  GPU   GI   CI              PID   Type   Process name              GPU Memory |\r\n" +
		"|        ID   ID                                                       Usage    |\r\n" +
		"|===============================================================================|\r\n" +
		strings.Join(rows, "\r\n") + "\r\n" +
		"+-------------------------------------------------------------------------------+"
}

func TestNVIDIAIdleOrdinaryDesktop(t *testing.T) {
	var apps, rows []string
	for i := 1; i <= 23; i++ {
		apps = append(apps, fmt.Sprintf("%d, C:\\Program Files\\Desktop\\ShellHost.exe", i))
		rows = append(rows, fmt.Sprintf("| 0   N/A  N/A   %d   C+G   ...\\Desktop\\ShellHost.exe    N/A  |", i))
	}
	rows = append(rows, "| 0   N/A  N/A    24    G    ...\\dwm.exe   N/A |")
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var calls []string
		err := sampleNVIDIAIdle(t.Context(), func(ctx context.Context, query string) (string, error) {
			calls = append(calls, query)
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) != 5*time.Second {
				t.Fatal("missing probe timeout")
			}
			switch query {
			case nvidiaComputeQuery:
				return strings.Join(apps, "\r\n") + "\r\n", nil
			case "":
				return nvidiaTestTable(rows...) + "\r\n", nil
			case nvidiaLoadQuery:
				return "25, 5, 5\r\n", nil
			default:
				t.Fatal("unexpected command")
				return "", nil
			}
		})
		want := []string{nvidiaComputeQuery, "", nvidiaLoadQuery, nvidiaLoadQuery, nvidiaLoadQuery, nvidiaComputeQuery, ""}
		if err != nil || !slices.Equal(calls, want) || time.Since(start) != 1400*time.Millisecond {
			t.Fatalf("err=%v calls=%v duration=%v", err, calls, time.Since(start))
		}
	})
}

func TestNVIDIAIdleLoad(t *testing.T) {
	for out, want := range map[string]error{
		"0,0,0": nil, "5, 4, 0": nil,
		"26,0,0": errNVIDIABusy, "0,6,0": errNVIDIABusy, "0,0,6": errNVIDIABusy,
		"0, 0, 0\r\n0, 0, 0": errNVIDIAUnknown, "0,\n0,0": errNVIDIAUnknown,
		"N/A,0,0": errNVIDIAUnknown, "0,0,0%": errNVIDIAUnknown, "0,-1,0": errNVIDIAUnknown,
		"0,0,101": errNVIDIAUnknown, "": errNVIDIAUnknown, "0,0": errNVIDIAUnknown, "0,0,0,0": errNVIDIAUnknown,
	} {
		if err := checkNVIDIALoad(out); err != want {
			t.Errorf("unexpected utilization result %q: %v", out, err)
		}
	}
}

func TestNVIDIAIdleProcessHandling(t *testing.T) {
	for out, want := range map[string]error{
		"": nil,
		"77, \"C:\\Program Files\\Demo, Inc\\app.exe\"": nil,
		"51, C:\\Program Files\\BLENDER.exe":            errNVIDIABusy,
		"8, pythonw.exe":                                errNVIDIABusy,
		"32, C:\\work\\ffmpeg.exe":                      errNVIDIABusy,
		"6, Adobe Media Encoder.exe":                    errNVIDIABusy,
		"Error communicating with driver":               errNVIDIAUnknown,
		"NaN, test.exe":                                 errNVIDIAUnknown, "0, test.exe": errNVIDIAUnknown,
		"34, [Insufficient Permissions]": errNVIDIAUnknown,
		"6, app.exe\r\nbad data":         errNVIDIAUnknown,
	} {
		if err := checkNVIDIAComputeApps(out); err != want {
			t.Errorf("unexpected process query result %v, expected %v", err, want)
		}
	}
	empty := "| No running processes found |"
	normal := "| 0 N/A N/A 48 C+G chrome.exe N/A |"
	for out, want := range map[string]error{
		nvidiaTestTable(empty):  nil,
		nvidiaTestTable(normal): nil,
		nvidiaTestTable(normal, "| 0 N/A N/A 42 C unknown.exe N/A |"): errNVIDIABusy,
		nvidiaTestTable("| 0 N/A N/A 42 M+C work.exe 300MiB |"):       errNVIDIABusy,
		nvidiaTestTable("| 0 N/A N/A 42 G obs64.exe N/A |"):           errNVIDIABusy,
		nvidiaTestTable("| 0 N/A N/A 42 C+G ...\\Resolve.exe N/A |"):  errNVIDIABusy,
		nvidiaTestTable("| 0 N/A N/A 42 O helper.exe N/A |"):          errNVIDIAUnknown,
		nvidiaTestTable("| 1 N/A N/A 42 G helper.exe N/A |"):          errNVIDIAUnknown,
		nvidiaTestTable(empty, normal):                                errNVIDIAUnknown,
		nvidiaTestTable():                                             errNVIDIAUnknown,
		nvidiaTestTable("unreadable"):                                 errNVIDIAUnknown,
		"":                                                            errNVIDIAUnknown, "driver failed": errNVIDIAUnknown,
		strings.TrimSuffix(nvidiaTestTable(normal), "+"): errNVIDIAUnknown,
	} {
		if err := checkNVIDIAProcessTable(out); err != want {
			t.Errorf("unexpected process table result %v, expected %v", err, want)
		}
	}
}

func TestNVIDIAIdleFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   int
		want error
	}{
		{"compute query", 1, errNVIDIAUnknown}, {"process table", 2, errNVIDIAUnknown},
		{"sample command", 4, errNVIDIAUnknown}, {"busy third sample", 5, errNVIDIABusy},
		{"new render after samples", 6, errNVIDIABusy}, {"new compute after samples", 7, errNVIDIABusy},
		{"command timeout", 1, context.DeadlineExceeded}, {"cancelled before start", 0, context.Canceled},
		{"cancelled during query", 2, context.Canceled}, {"cancelled during delay", 3, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.at == 0 {
					cancel()
				}
				n := 0
				err := sampleNVIDIAIdle(ctx, func(op context.Context, q string) (string, error) {
					n++
					if n == tc.at {
						switch tc.name {
						case "command timeout":
							<-op.Done()
						case "cancelled during query":
							cancel()
						case "cancelled during delay":
							time.AfterFunc(100*time.Millisecond, cancel)
						case "busy third sample":
							return "0, 25, 0", nil
						case "new render after samples":
							return "7, secret-python.exe", nil
						case "new compute after samples":
							return nvidiaTestTable("| 0 N/A N/A 89 C secret.exe N/A |"), nil
						default:
							return "", errors.New("process secret.exe")
						}
					}
					switch q {
					case nvidiaComputeQuery:
						return "", nil
					case "":
						return nvidiaTestTable("| No running processes found |"), nil
					default:
						return "5,0,0", nil
					}
				})
				if err != tc.want || n != tc.at || strings.Contains(err.Error(), "secret") {
					t.Fatalf("err=%v calls=%d", err, n)
				}
			})
		})
	}
}
