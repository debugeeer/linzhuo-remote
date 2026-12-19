package host

import (
	"testing"
	"time"
)

func TestRTTReplay(t *testing.T) {
	// One high-RTT receiver report was visible in two consecutive 2 s
	// sender windows. The next independent sample was already healthy.
	for _, tc := range []struct {
		name               string
		cap, spike, normal int
		first, second      float64
	}{
		{"wifi", 10000, 125, 13, 1004, 1156},
		{"wired", 14000, 196, 12, 2214, 1381},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			c := newBitrateController(0, start)
			s := adaptSample{winPkts: 300, capKbps: tc.cap, rttMs: tc.spike, targetFPS: 60, actualFPS: 55, viewerFPS: 55, decMs: 5}
			for i, kbps := range []float64{tc.first, tc.second, tc.second} {
				s.now, s.actualKbps = start.Add(time.Duration(6+2*i)*time.Second), kbps
				s.repeatedViewer = i == 1
				if i == 2 {
					s.rttMs = tc.normal
				}
				if _, _, reason, changed := c.observeSample(s); changed {
					t.Fatalf("unexpected restart in window %d: %s", i+1, reason)
				}
			}
			if c.badWindows != 0 {
				t.Fatal("healthy new sample did not clear spike")
			}
		})
	}
}

func TestRepeatedRTTDoesNotHideRealCongestion(t *testing.T) {
	for _, tc := range []struct {
		name  string
		loss  float64
		fresh bool
	}{
		{"new high RTT after duplicate", 0, true},
		{"new receiver loss while RTT unchanged", 0.06, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			c := newBitrateController(0, start)
			s := adaptSample{winPkts: 600, capKbps: 10000, rttMs: 115, actualKbps: 5500}
			for i := range 3 {
				s.now = start.Add(time.Duration(6+2*i) * time.Second)
				s.repeatedViewer = i == 1 || (i == 2 && !tc.fresh)
				if i == 2 {
					s.loss = tc.loss
				}
				_, _, _, changed := c.observeSample(s)
				if changed != (i == 2) {
					t.Fatalf("window %d: changed=%t", i+1, changed)
				}
			}
		})
	}
}
