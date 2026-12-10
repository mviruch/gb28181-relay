package sipua

import "context"

// StartRegister begins REGISTER + keepalive for this device if not already running.
// parent should be the process lifetime context; canceling it stops the loop.
func (d *DeviceUA) StartRegister(parent context.Context) {
	d.regMu.Lock()
	defer d.regMu.Unlock()
	if d.registering {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	d.regCancel = cancel
	d.regDone = done
	d.registering = true
	go func() {
		defer close(done)
		d.runRegisterLoop(ctx)
		d.regMu.Lock()
		d.registering = false
		d.regCancel = nil
		d.regDone = nil
		d.regMu.Unlock()
	}()
	d.log.Info("REGISTER loop started")
}

// StopRegister stops the REGISTER loop. When doUnregister is true it also
// sends REGISTER Expires:0. Offline handling should pass false so we only
// send SIP BYE for media and do not unregister.
func (d *DeviceUA) StopRegister(doUnregister bool) {
	d.regMu.Lock()
	cancel := d.regCancel
	done := d.regDone
	d.regMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	// Read regOK after the loop exited so a REGISTER that succeeded just
	// before cancellation is still unregistered.
	if doUnregister && d.regOK.Load() {
		_ = d.unregister(context.Background())
	}
}

// IsRegistering reports whether the REGISTER loop is running.
func (d *DeviceUA) IsRegistering() bool {
	d.regMu.Lock()
	defer d.regMu.Unlock()
	return d.registering
}
