package log

import (
	"time"

	"github.com/lixenwraith/log/formatter"
	"github.com/lixenwraith/log/sanitizer"
)

// Log level constants
const (
	LevelTrace int64 = -8
	LevelDebug int64 = -4
	LevelInfo  int64 = 0
	LevelWarn  int64 = 4
	LevelError int64 = 8
)

// Heartbeat log levels
const (
	LevelProc int64 = 12
	LevelDisk int64 = 16
	LevelSys  int64 = 20
)

// Record flags for controlling output structure
const (
	FlagRaw            = formatter.FlagRaw // Bypasses both formatter and sanitizer
	FlagShowTimestamp  = formatter.FlagShowTimestamp
	FlagShowLevel      = formatter.FlagShowLevel
	FlagStructuredJSON = formatter.FlagStructuredJSON
	FlagKV             = formatter.FlagKV
	FlagNoTimestamp    = formatter.FlagNoTimestamp
	FlagNoLevel        = formatter.FlagNoLevel
	FlagDefault        = formatter.FlagDefault
)

// Sanitizer policies
const (
	PolicyRaw   = sanitizer.PolicyRaw
	PolicyJSON  = sanitizer.PolicyJSON
	PolicyTxt   = sanitizer.PolicyTxt
	PolicyShell = sanitizer.PolicyShell
)

// Storage
const (
	// Threshold for triggering reactive disk check
	reactiveCheckThresholdBytes int64 = 10 * 1024 * 1024
	// Size multiplier for KB, MB: decimal units throughout
	sizeMultiplier = 1000
	bytesPerMB     = sizeMultiplier * sizeMultiplier
)

// Timers
const (
	// Minimum wait time used throughout the package
	minWaitTime = 10 * time.Millisecond
	// Record time between checks that the log path still names the open file:
	// at most ten a second, whatever the rate, and one before a record that
	// follows a pause. Bounds the writes lost to a file removed under the logger
	pathCheckInterval = 100 * time.Millisecond
	// Time between tries of a rotation that failed: until one succeeds
	// records go to the file left under the path, or drop when none is
	rotateRetryInterval = 100 * time.Millisecond
	// Least wait of a restart from ApplyConfig for the old processor to drain:
	// a restart that times out leaves the logger stopped, so it outlasts load
	restartWaitTime = 5 * time.Second
	// Factors to adjust check interval
	adaptiveIntervalFactor float64 = 1.5 // Slow down
	adaptiveSpeedUpFactor  float64 = 0.8 // Speed up
)
