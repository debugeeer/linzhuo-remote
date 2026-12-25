package main

import "testing"

func TestLegacyInstallerSelection(t *testing.T) {
	const dir = `C:\Program Files\Linzhuo`
	for _, x := range []struct {
		v, path string
		want    bool
	}{
		{"0.7.8", dir + `\`, true}, {"1.0.73", dir, false}, {"0.7.8", dir + "Service", false}, {"0.7.8", `D:\Custom\Linzhuo`, false},
	} {
		if staleInstaller("邻桌 Linzhuo", "Linzhuo Project", x.v, "0.7.8", x.path, dir) != x.want {
			t.Fatal(x)
		}
	}
}
