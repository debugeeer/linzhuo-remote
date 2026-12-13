package capture

import "testing"

func TestClassifyMacHardware(t *testing.T) {
	cases := []struct {
		name string
		arch string
		cpu  string
		cpus int
		want string
	}{
		{"apple silicon arm64", "arm64", "Apple M2 Pro", 10, "apple"},
		{"apple silicon rosetta", "amd64", "Apple M1 Max", 10, "apple"},
		{"2016 mbp15 i7-6700hq", "amd64", "Intel(R) Core(TM) i7-6700HQ CPU @ 2.60GHz", 4, "macos-low"},
		{"2018 mbp15 i7-8750h", "amd64", "Intel(R) Core(TM) i7-8750H CPU @ 2.20GHz", 6, "macos-mid"},
		{"2019 mbp16 i9-9880h", "amd64", "Intel(R) Core(TM) i9-9880H CPU @ 2.30GHz", 8, "macos-mid"},
		{"2020 mbp13 ice lake 4c", "amd64", "Intel(R) Core(TM) i5-1038NG7 CPU @ 2.00GHz", 4, "macos-mid"},
		{"2020 imac 5k comet lake", "amd64", "Intel(R) Core(TM) i9-10910 CPU @ 3.60GHz", 10, "macos-mid"},
		{"2019 mac pro xeon w", "amd64", "Intel(R) Xeon(R) W-3223 CPU @ 3.50GHz", 8, "macos-mid"},
		{"2013 mac pro xeon e5 v2", "amd64", "Intel(R) Xeon(R) CPU E5-1650 v2 @ 3.50GHz", 6, "macos-low"},
		{"2015 mbp15 haswell 4c", "amd64", "Intel(R) Core(TM) i7-4770HQ CPU @ 2.20GHz", 4, "macos-low"},
		{"2017 mbp13 dual-core", "amd64", "Intel(R) Core(TM) i5-7360U CPU @ 2.30GHz", 2, "macos-low"},
		{"2020 mba dual-core i3", "amd64", "Intel(R) Core(TM) i3-1000NG4 CPU @ 1.10GHz", 2, "macos-low"},
		{"2016 macbook 12 core m5", "amd64", "Intel(R) Core(TM) m5-6Y54 CPU @ 1.20GHz", 2, "macos-low"},
		{"unknown empty fallback", "amd64", "", 0, "macos"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyMacHardware(tc.arch, tc.cpu, tc.cpus); got != tc.want {
				t.Fatalf("classifyMacHardware(%q, %q, %d) = %q, want %q", tc.arch, tc.cpu, tc.cpus, got, tc.want)
			}
		})
	}
}
