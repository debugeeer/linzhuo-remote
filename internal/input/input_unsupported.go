//go:build !windows && !darwin && !linux

package input

import "errors"

var errUnsupported = errors.New("remote input is unavailable on this operating system")

type nativeInput struct{}

func openNativeInput() (nativeInput, error)   { return nativeInput{}, errUnsupported }
func (*nativeInput) move(Event, int) error    { return errUnsupported }
func (*nativeInput) button(Event, bool) error { return errUnsupported }
func (*nativeInput) key(Event, bool) error    { return errUnsupported }
func (*nativeInput) wheel(Event) error        { return errUnsupported }
func (*nativeInput) reset()                         {}
func (*nativeInput) setDisplayBounds(DisplayBounds) {}
func (*nativeInput) sas() error                     { return errUnsupported }
