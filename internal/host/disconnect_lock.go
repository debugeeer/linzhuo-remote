package host

// Only opening the control channel arms this session. A failed negotiation,
// discovery probe or pending approval must never lock a local desktop.
func (s *session) armDisconnectLock(bind func(bool) (func() error, error)) {
	h := s.host
	if !h.options.policy.read().LockOnDisconnect {
		return
	}
	s.endLockMu.Lock()
	defer s.endLockMu.Unlock()
	h.mu.Lock()
	active := h.active == s && s.ctx.Err() == nil
	h.mu.Unlock()
	if !active || s.lockOnEnd != nil {
		return
	}
	lock, err := bind(h.options.serviceMode)
	if err != nil {
		if h.logger != nil {
			h.logger.Printf("[host] 无法绑定断开锁屏的本机会话: %v", err)
		}
		return
	}
	s.lockOnEnd = lock
}

// syncDisconnectLock reconciles an active session's disconnect-lock binding
// after a live policy edit. Must not be called while holding s.host.mu.
func (s *session) syncDisconnectLock(bind func(bool) (func() error, error)) {
	if s == nil || s.host == nil || s.ctx == nil {
		return
	}
	if !s.host.options.policy.read().LockOnDisconnect {
		s.endLockMu.Lock()
		s.lockOnEnd = nil
		s.endLockMu.Unlock()
		return
	}
	if s.controlArmed.Load() {
		s.armDisconnectLock(bind)
	}
}

// clearDisconnectLock disarms any pending disconnect-lock callback on this
// session. Used by EmergencyLockdown so screen locking is controlled explicitly.
func (s *session) clearDisconnectLock() {
	if s == nil {
		return
	}
	s.endLockMu.Lock()
	s.lockOnEnd = nil
	s.endLockMu.Unlock()
}

// The host reserves active until close returns from this call. Do not defer
// this work to a goroutine that could lock a later controller's desktop.
func (s *session) lockAfterDisconnect() {
	s.endLockMu.Lock()
	lock := s.lockOnEnd
	s.lockOnEnd = nil
	s.endLockMu.Unlock()
	if lock == nil {
		return
	}
	h := s.host
	if !h.options.policy.read().LockOnDisconnect {
		return
	}
	h.mu.Lock()
	active := h.active == s
	h.mu.Unlock()
	if !active {
		return
	}
	if err := lock(); err != nil && h.logger != nil {
		h.logger.Printf("[host] 断开后无法确认本机锁屏: %v", err)
	}
}
