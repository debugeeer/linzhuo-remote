package diag

import (
	"slices"
	"testing"
)

func TestLiveTailIncludesQueuedRecordsOnce(t *testing.T) {
	live := []string{"start", "two", "queued"}
	for _, disk := range [][]string{{"previous"}, {"previous", "start"}, {"previous", "start", "two"}, {"previous", "start", "two", "queued"}} {
		if got := withLiveTail(disk, live); !slices.Equal(got, []string{"previous", "start", "two", "queued"}) {
			t.Fatal(got)
		}
	}
	if got := withLiveTail([]string{"two"}, live); !slices.Equal(got, []string{"two", "queued"}) {
		t.Fatal(got)
	}
}
