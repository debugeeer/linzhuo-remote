//go:build !windows && !darwin && !linux

package terminal

// Start reports that interactive remote terminals are unsupported on this platform.
func Start(_ StartOptions) (PTY, error) {
	return nil, ErrUnsupported
}
