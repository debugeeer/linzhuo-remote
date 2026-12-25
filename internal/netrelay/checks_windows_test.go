//go:build relaytrial

package netrelay

import "testing"

func TestTrialChecksReadOnly(t *testing.T) {
	f, p, fake := takeoverFixture(t)
	consentAdoption(t, f)
	defer f.m.Stop()
	p.journal.Request.WinHTTP = true
	fake.values["HTTP_PROXY"] = "changed"
	fake.failConfirm = true
	before := proxyJSON(fake.values)
	got := f.m.TrialChecks(f.cfg)
	if got["source"] != "adopted" || got["system"] != "match" || got["HTTP_PROXY"] != "different" || got["NO_PROXY"] != "match" || got["userWinHTTP"] != "unavailable" || proxyJSON(fake.values) != before {
		t.Fatal(got)
	}
	fake.failConfirm = false
	p.journal.Request.WinHTTP = false
	if got = f.m.TrialChecks(f.cfg); got["userWinHTTP"] != "unmanaged" {
		t.Fatal(got)
	}
}
