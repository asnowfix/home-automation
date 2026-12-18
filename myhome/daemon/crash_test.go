package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The crash tests re-exec the test binary: the child installs crash output exactly as the daemon
// does, then dies in the requested way. The parent inspects the file.
const (
	crashHelperEnv = "MYHOME_CRASH_HELPER"
	crashDirEnv    = "MYHOME_CRASH_DIR"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(crashHelperEnv); mode != "" {
		crashHelper(mode, os.Getenv(crashDirEnv))
		os.Exit(0) // not reached for crashing modes
	}
	os.Exit(m.Run())
}

func crashHelper(mode, dir string) {
	if _, err := installCrashOutput(dir, time.Now()); err != nil {
		panic(err)
	}
	switch mode {
	case "panic":
		panic("test-panic-909")
	case "fatal":
		m := map[int]int{}
		for i := 0; i < 8; i++ {
			go func() {
				for {
					m[0]++ // unsynchronised on purpose: fatal error, recover cannot catch it
				}
			}()
		}
		select {}
	}
}

func runCrashChild(t *testing.T, mode string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "crashes")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), crashHelperEnv+"="+mode, crashDirEnv+"="+dir, "GOTRACEBACK=all")
	if err := cmd.Run(); err == nil {
		t.Fatal("child exited cleanly, expected a crash")
	}
	b, err := os.ReadFile(filepath.Join(dir, crashFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCrashOutput_Panic(t *testing.T) {
	out := runCrashChild(t, "panic")
	for _, want := range []string{"panic: test-panic-909", "goroutine "} {
		if !strings.Contains(out, want) {
			t.Errorf("crash file lacks %q:\n%s", want, out)
		}
	}
}

func TestCrashOutput_FatalError(t *testing.T) {
	out := runCrashChild(t, "fatal")
	// Measured with go1.27: the "fatal error: ..." header line goes to stderr only; the crash
	// file holds the stacks, whose top frame is the runtime's fatal/throw call.
	if !strings.Contains(out, "goroutine ") || !strings.Contains(out, ".fatal(") {
		t.Errorf("crash file lacks goroutine stacks or the runtime fatal frame:\n%s", out)
	}
	// all goroutines, not just the faulting one
	if n := strings.Count(out, "goroutine "); n < 3 {
		t.Errorf("expected stacks of several goroutines, got %d:\n%s", n, out)
	}
}

func TestRotateCrashFiles_Bounded(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	for i := 0; i < crashKeep+4; i++ {
		if err := os.WriteFile(filepath.Join(dir, crashFile), []byte("trace"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := rotateCrashFiles(dir, base.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "crash-*.log"))
	if len(files) != crashKeep {
		t.Fatalf("kept %d rotated files, want %d: %v", len(files), crashKeep, files)
	}
	newest := filepath.Join(dir, "crash-"+base.Add(time.Duration(crashKeep+3)*time.Minute).Format(crashTimeStamp)+".log")
	if _, err := os.Stat(newest); err != nil {
		t.Errorf("newest rotated file missing: %v", err)
	}
	oldest := filepath.Join(dir, "crash-"+base.Format(crashTimeStamp)+".log")
	if _, err := os.Stat(oldest); err == nil {
		t.Error("oldest rotated file should have been pruned")
	}
}

func TestRotateCrashFiles_EmptyFileKept(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, crashFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rotateCrashFiles(dir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "crash-*.log")); len(files) != 0 {
		t.Errorf("clean-exit (empty) file must not be rotated: %v", files)
	}
}
