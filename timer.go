package log

import "time"

// setupProcessingTimers creates the timers of one processor run. Validate
// holds each interval positive, the disk check's within the adaptive bounds.
func (l *Logger) setupProcessingTimers() *TimerSet {
	timers := &TimerSet{}
	c := l.getConfig()

	timers.flushInterval = time.Duration(c.FlushIntervalMs) * time.Millisecond
	timers.flushTimer = time.NewTimer(timers.flushInterval)
	timers.flushTimer.Stop()
	timers.retentionChan = l.setupRetentionTimer(timers)
	timers.diskInterval = time.Duration(c.DiskCheckIntervalMs) * time.Millisecond
	if c.EnableFile { // a console alone has no limits to check
		timers.diskCheckTicker = time.NewTicker(timers.diskInterval)
		timers.diskCheckChan = timers.diskCheckTicker.C
	}
	timers.heartbeatChan = l.setupHeartbeatTimer(timers)
	return timers
}

func (l *Logger) setupRetentionTimer(timers *TimerSet) <-chan time.Time {
	c := l.getConfig()
	retentionPeriodHrs := c.RetentionPeriodHrs
	retentionCheckMins := c.RetentionCheckMins
	retentionDur := time.Duration(retentionPeriodHrs * float64(time.Hour))
	retentionCheckInterval := time.Duration(retentionCheckMins * float64(time.Minute))

	if c.EnableFile && retentionDur > 0 && retentionCheckInterval > 0 {
		timers.retentionTicker = time.NewTicker(retentionCheckInterval)
		l.updateEarliestFileTime()
		return timers.retentionTicker.C
	}
	return nil
}

func (l *Logger) setupHeartbeatTimer(timers *TimerSet) <-chan time.Time {
	c := l.getConfig()
	if c.HeartbeatLevel > 0 {
		timers.heartbeatTicker = time.NewTicker(time.Duration(c.HeartbeatIntervalS) * time.Second)
		return timers.heartbeatTicker.C
	}
	return nil
}

func (l *Logger) stopProcessingTimers(timers *TimerSet) {
	timers.flushTimer.Stop()
	if timers.diskCheckTicker != nil {
		timers.diskCheckTicker.Stop()
	}
	if timers.retentionTicker != nil {
		timers.retentionTicker.Stop()
	}
	if timers.heartbeatTicker != nil {
		timers.heartbeatTicker.Stop()
	}
}
