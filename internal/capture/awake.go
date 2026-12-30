package capture

import "sync"

var (
	awakeMu      sync.Mutex
	awakeRefs    int
	awakeRelease func()
)

// KeepDisplayAwake prevents the host display and system from entering idle
// sleep or Modern Standby until the returned release callback is invoked.
// Nested callers (for example a remote session spanning background capture
// pauses and individual capture.Start runs) share a single platform assertion.
func KeepDisplayAwake() func() {
	awakeMu.Lock()
	if awakeRefs == 0 {
		awakeRelease = acquireDisplayAwake()
	}
	awakeRefs++
	awakeMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			awakeMu.Lock()
			awakeRefs--
			var release func()
			if awakeRefs == 0 {
				release = awakeRelease
				awakeRelease = nil
			}
			awakeMu.Unlock()
			if release != nil {
				release()
			}
		})
	}
}
