//go:build crashtest

package daemon

import (
	"os"
	"time"

	"github.com/go-logr/logr"
)

// crashTestTrigger crashes the daemon on purpose, for verifying crash capture (#909) against a
// local daemon. Only compiled with `-tags crashtest`; never part of a release build.
// MYHOME_CRASHTEST=panic|fatal selects the failure class.
func crashTestTrigger(log logr.Logger) {
	mode := os.Getenv("MYHOME_CRASHTEST")
	if mode == "" {
		return
	}
	log.Info("crashtest build: crashing on purpose", "mode", mode)
	go func() {
		time.Sleep(3 * time.Second)
		switch mode {
		case "panic":
			panic("crashtest: deliberate unrecovered panic")
		case "fatal":
			m := map[int]int{}
			for i := 0; i < 4; i++ {
				go func() {
					for {
						m[0]++
					}
				}()
			}
		}
	}()
}
