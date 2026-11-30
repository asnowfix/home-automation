//go:build !crashtest

package daemon

import "github.com/go-logr/logr"

// crashTestTrigger is a no-op in release builds; see crash_trigger_on.go.
func crashTestTrigger(logr.Logger) {}
