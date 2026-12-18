package daemon

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"time"
)

// Crash capture (#909). The NAS journal is volatile and rotates in minutes, so the traceback of a
// dying daemon is gone before anyone looks. debug.SetCrashOutput makes the Go runtime write the
// fatal traceback (unrecovered panic, or a fatal error such as "concurrent map writes" that
// recover cannot catch) to a file we opened at startup. How much it prints is set by GOTRACEBACK
// (the systemd unit sets "all"; "crash" would also dump core, which we do not want).
//
// Not covered: SIGKILL and the OOM-killer (the runtime never runs), hangs (#910), and power loss
// before the page cache reaches disk.
const (
	crashDir       = "crashes" // relative to the working directory, like myhome.db
	crashFile      = "crash.log"
	crashKeep      = 5 // rotated files kept next to the current one
	crashTimeStamp = "20060102-150405.000"
)

// installCrashOutput prepares dir, moves a non-empty previous crash file aside, prunes old ones
// and points the runtime's crash output at a fresh file. It is called only by `daemon run`, never
// by `ctl`, so a ctl crash cannot clobber the daemon's files. The returned func uninstalls the
// output and closes the file.
func installCrashOutput(dir string, now time.Time) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create crash dir: %w", err)
	}
	if err := rotateCrashFiles(dir, now); err != nil {
		return nil, err
	}
	// 0600: tracebacks can hold device names and MQTT topics.
	f, err := os.OpenFile(filepath.Join(dir, crashFile), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open crash file: %w", err)
	}
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		f.Close()
		return nil, fmt.Errorf("set crash output: %w", err)
	}
	return func() {
		debug.SetCrashOutput(nil, debug.CrashOptions{})
		f.Close()
	}, nil
}

// rotateCrashFiles renames a non-empty crash.log to crash-<timestamp>.log (an empty one means the
// previous run exited cleanly and is reused), then keeps only the newest crashKeep rotated files.
func rotateCrashFiles(dir string, now time.Time) error {
	cur := filepath.Join(dir, crashFile)
	if st, err := os.Stat(cur); err == nil && st.Size() > 0 {
		dst := filepath.Join(dir, "crash-"+now.UTC().Format(crashTimeStamp)+".log")
		if err := os.Rename(cur, dst); err != nil {
			return fmt.Errorf("rotate crash file: %w", err)
		}
	}
	old, err := filepath.Glob(filepath.Join(dir, "crash-*.log"))
	if err != nil {
		return err
	}
	sort.Strings(old) // fixed-width UTC timestamps sort chronologically
	for len(old) > crashKeep {
		if err := os.Remove(old[0]); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("prune crash file: %w", err)
		}
		old = old[1:]
	}
	return nil
}
