//go:build !windows || !curtaintrial || !relaytrial

package host

import "context"

const curtainTrialEnabled = false

func (*Desktop) runCurtainTrial(context.Context, bool) {}
