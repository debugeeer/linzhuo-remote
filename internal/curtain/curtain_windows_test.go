package curtain

import (
	"testing"
)

// These tests never call the OS or create a window.
func TestLayoutAndBounds(t *testing.T) {
	a := screen{1, rect{-1920, -200, 0, 880}, [32]uint16{'a'}}
	b := screen{2, rect{0, 0, 1920, 1080}, [32]uint16{'b'}}
	if !validLayout([]screen{a, b}) {
		t.Fatal("valid negative monitor offset rejected")
	}
	if validLayout(nil) {
		t.Fatal("no screens")
	}
	for name, rectangle := range map[string]rect{
		"overlap":  {-10, 0, 1900, 1070},
		"tiny":     {0, 0, 200, 120},
		"overflow": {-2147483648, 0, 2147483647, 200},
		"inverted": {1900, 0, 0, 1080},
	} {
		c := b
		c.Bounds = rectangle
		if validLayout([]screen{a, c}) {
			t.Fatal(name)
		}
	}
	b.Monitor = a.Monitor
	if validLayout([]screen{a, b}) {
		t.Fatal("accepted duplicate monitor")
	}
}

func TestSourceIsOnlyAnAddress(t *testing.T) {
	for raw, want := range map[string]string{
		"192.168.0.10:1234":  "192.168.0.10",
		"::ffff:100.88.2.1":  "100.88.2.1",
		"fe80::2%Zone\nname": "fe80::2",
	} {
		got, err := sourceAddress(raw)
		if err != nil || got != want {
			t.Fatalf("got %q, %v", got, err)
		}
	}
	for _, bad := range []string{"", "name", "192.168.1.2\nowner", "0.0.0.0", "ff02::1"} {
		if _, err := sourceAddress(bad); err == nil {
			t.Fatalf("unexpected source %q", bad)
		}
	}
}

func TestExitRequiresBothActivityRegistrations(t *testing.T) {
	d := []activityRegistration{{1, 2, 0x100, 5}, {1, 6, 0x100, 5}}
	if !coversActivity(d, 5) || coversActivity(d, 6) || coversActivity(d[:1], 5) {
		t.Fatal("wrong target")
	}
	d[0].Flags |= 0x30
	if coversActivity(d, 5) {
		t.Fatal("invalid activity flags")
	}
	c := &cover{}
	c.stop("first")
	c.stop("second")
	if c.reason != "first" {
		t.Fatal("replaced stop reason")
	}
}
