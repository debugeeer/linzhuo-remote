//go:build !darwin

package netinfo

import "context"

func platformNetworkDiagnostics(context.Context) *NetworkDiagnostics {
	return nil
}
