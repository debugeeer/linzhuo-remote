package diag

import "sync/atomic"

// PasteReport is per trial process, never per document, user or keystroke.
// It contains no timestamps, clipboard sequences, application names or data.
type PasteReport struct {
	TextRead    uint64 `json:"textRead,omitempty"`
	Unchanged   uint64 `json:"unchanged,omitempty"`
	Other       uint64 `json:"other,omitempty"`
	ReadFailed  uint64 `json:"readFailed,omitempty"`
	ZeroSeq     uint64 `json:"zeroSeq,omitempty"`
	TextApplied uint64 `json:"textApplied,omitempty"`
	KeptTarget  uint64 `json:"keptTarget,omitempty"`
	PasteFailed uint64 `json:"pasteFailed,omitempty"`
}

var trialPaste struct {
	read, unchanged, other, readFailed, zeroSeq atomic.Uint64
	applied, kept, failed                       atomic.Uint64
}

// CountZeroSequence records a Windows clipboard that has not changed since
// boot (or a desktop without clipboard access). It is not a failure.
func CountZeroSequence() { trialPaste.zeroSeq.Add(1) }

func CountPasteCheck(kind string, failed bool) {
	switch {
	case failed:
		trialPaste.readFailed.Add(1)
	case kind == "text":
		trialPaste.read.Add(1)
	case kind == "unchanged":
		trialPaste.unchanged.Add(1)
	default:
		trialPaste.other.Add(1)
	}
}

func CountTextPaste(kept, failed bool) {
	switch {
	case failed:
		trialPaste.failed.Add(1)
	case kept:
		trialPaste.kept.Add(1)
	default:
		trialPaste.applied.Add(1)
	}
}

func TrialPasteReport() *PasteReport {
	report := PasteReport{
		TextRead: trialPaste.read.Load(), Unchanged: trialPaste.unchanged.Load(),
		Other: trialPaste.other.Load(), ReadFailed: trialPaste.readFailed.Load(),
		ZeroSeq:     trialPaste.zeroSeq.Load(),
		TextApplied: trialPaste.applied.Load(), KeptTarget: trialPaste.kept.Load(),
		PasteFailed: trialPaste.failed.Load(),
	}
	if report == (PasteReport{}) {
		return nil
	}
	return &report
}
