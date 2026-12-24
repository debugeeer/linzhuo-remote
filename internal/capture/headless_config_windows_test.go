package capture

import (
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestHeadlessOptInRequiresValidMachineDWORD(t *testing.T) {
	for _, tc := range []struct {
		value uint64
		kind  uint32
		err   error
		want  bool
	}{
		{1, registry.DWORD, nil, true},
		{0, registry.DWORD, nil, false},
		{2, registry.DWORD, nil, false},
		{1, registry.QWORD, nil, false},
		{1, registry.DWORD, registry.ErrNotExist, false},
	} {
		if got := headlessOptedIn(tc.value, tc.kind, tc.err); got != tc.want {
			t.Errorf("unexpected consent for %+v", tc)
		}
	}
}
