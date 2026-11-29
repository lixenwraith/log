package log

import (
	"fmt"
	"math"
	"runtime"
	"time"
)

// handleHeartbeat processes a heartbeat timer tick
func (l *Logger) handleHeartbeat() {
	heartbeatLevel := l.getConfig().HeartbeatLevel
	if heartbeatLevel >= 1 {
		l.logProcHeartbeat()
	}

	if heartbeatLevel >= 2 {
		l.logDiskHeartbeat()
	}

	if heartbeatLevel >= 3 {
		l.logSysHeartbeat()
	}
}

// logProcHeartbeat logs process/logger statistics heartbeat
func (l *Logger) logProcHeartbeat() {
	processed := l.state.TotalLogsProcessed.Load()
	sequence := l.state.HeartbeatSequence.Add(1)

	var uptimeHours float64
	if startTime, ok := l.state.LoggerStartTime.Load().(time.Time); ok && !startTime.IsZero() {
		uptimeHours = time.Since(startTime).Hours()
	}
	totalDropped := l.state.TotalDroppedLogs.Load()
	// Reset at the attempt: a dropped PROC heartbeat loses the interval count,
	// which the total still holds
	droppedInInterval := l.state.DroppedLogs.Swap(0)

	procArgs := []any{
		"type", "proc",
		"sequence", sequence,
		"uptime_hours", fmt.Sprintf("%.2f", uptimeHours),
		"processed_logs", processed,
		"total_dropped_logs", totalDropped,
	}

	if droppedInInterval > 0 {
		procArgs = append(procArgs, "dropped_since_last", droppedInInterval)
	}

	l.writeHeartbeatRecord(LevelProc, procArgs)
}

// logDiskHeartbeat logs disk/file statistics heartbeat
func (l *Logger) logDiskHeartbeat() {
	sequence := l.state.HeartbeatSequence.Load()
	rotations := l.state.TotalRotations.Load()
	deletions := l.state.TotalDeletions.Load()

	c := l.getConfig()
	currentSizeMB := float64(l.state.CurrentSize.Load()) / bytesPerMB
	totalSizeMB, fileCount := -1.0, -1 // -1 when the directory cannot be read

	dirSize, err := l.getLogDirSize(c)
	if err == nil {
		totalSizeMB = float64(dirSize) / bytesPerMB
	} else {
		l.internalLog("warning - heartbeat failed to get dir size: %v\n", err)
	}

	count, err := l.getLogFileCount(c)
	if err == nil {
		fileCount = count
	} else {
		l.internalLog("warning - heartbeat failed to get file count: %v\n", err)
	}

	diskArgs := []any{
		"type", "disk",
		"sequence", sequence,
		"rotated_files", rotations,
		"deleted_files", deletions,
		"reopened_files", l.state.TotalReopens.Load(),
		"total_log_size_mb", fmt.Sprintf("%.2f", totalSizeMB),
		"log_file_count", fileCount,
		"current_file_size_mb", fmt.Sprintf("%.2f", currentSizeMB),
		"disk_status_ok", l.state.DiskStatusOK.Load(),
	}

	// Omitted where it cannot be read
	if freeSpace, err := l.getDiskFreeSpace(c.Directory); err == nil && freeSpace != math.MaxInt64 {
		diskArgs = append(diskArgs, "disk_free_mb", fmt.Sprintf("%.2f", float64(freeSpace)/bytesPerMB))
	}

	l.writeHeartbeatRecord(LevelDisk, diskArgs)
}

// logSysHeartbeat logs system/runtime statistics heartbeat
func (l *Logger) logSysHeartbeat() {
	sequence := l.state.HeartbeatSequence.Load()

	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)

	sysArgs := []any{
		"type", "sys",
		"sequence", sequence,
		"alloc_mb", fmt.Sprintf("%.2f", float64(memStats.Alloc)/bytesPerMB),
		"sys_mb", fmt.Sprintf("%.2f", float64(memStats.Sys)/bytesPerMB),
		"num_gc", memStats.NumGC,
		"num_goroutine", runtime.NumGoroutine(),
	}

	l.writeHeartbeatRecord(LevelSys, sysArgs)
}

// writeHeartbeatRecord creates and sends a heartbeat record, bypassing the level gate
func (l *Logger) writeHeartbeatRecord(level int64, args []any) {
	if l.state.LoggerDisabled.Load() || l.state.ShutdownCalled.Load() {
		return
	}

	record := logRecord{
		heartbeat: true,
		Flags:     FlagDefault | FlagKV,
		TimeStamp: time.Now(),
		Level:     level,
		Args:      args,
	}

	l.sendLogRecord(record)
}
