package vacuum

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/asnowfix/home-automation/internal/myhome"
)

var cliNow = time.Date(2026, time.March, 10, 12, 0, 0, 0, time.UTC)

func TestParseRoomSpecs(t *testing.T) {
	got := parseRoomSpecs([]string{"kitchen:daily", "lounge", "bedroom:rotation", "a:b"})
	want := []myhome.VacuumAgendaRoomSpec{
		{Room: "kitchen", Cadence: "daily"}, {Room: "lounge"}, {Room: "bedroom", Cadence: "rotation"}, {Room: "a:b"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("specs = %+v, want %+v", got, want)
	}
}

func TestSkipParams(t *testing.T) {
	t.Cleanup(func() { skipUntil, skipDays, skipClear = "", 0, false })

	skipUntil, skipDays, skipClear = "", 0, false
	if p, err := skipParams("lounge", cliNow); err != nil || !p.Until.IsZero() || p.Clear {
		t.Errorf("default = %+v, %v (the daemon picks the default end)", p, err)
	}
	skipDays = 3
	if p, err := skipParams("lounge", cliNow); err != nil || !p.Until.Equal(cliNow.AddDate(0, 0, 3)) {
		t.Errorf("days = %+v, %v", p, err)
	}
	skipDays, skipUntil = 0, "2026-03-12T08:00:00+01:00"
	if p, err := skipParams("lounge", cliNow); err != nil || !p.Until.Equal(time.Date(2026, 3, 12, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("until = %+v, %v", p, err)
	}
	skipUntil = "tomorrow"
	if _, err := skipParams("lounge", cliNow); err == nil {
		t.Error("a bad --until must be refused")
	}
	skipUntil, skipClear = "", true
	if p, err := skipParams("lounge", cliNow); err != nil || !p.Clear {
		t.Errorf("clear = %+v, %v", p, err)
	}
	skipDays = 2
	if _, err := skipParams("lounge", cliNow); err == nil {
		t.Error("--clear with --days must be refused")
	}
	skipClear, skipDays = false, -1
	if _, err := skipParams("lounge", cliNow); err == nil {
		t.Error("negative --days must be refused")
	}
}

// The CLI only relays the RPC.
func TestAgendaSetCallsOnlyTheRPC(t *testing.T) {
	fake := myhome.NewFakeClient()
	fake.SetResult(myhome.VacuumAgendaSet, &myhome.VacuumAgendaResult{})
	old := myhome.TheClient
	myhome.TheClient = fake
	t.Cleanup(func() { myhome.TheClient = old })

	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	if err := runAgenda(cmd, myhome.VacuumAgendaSet, &myhome.VacuumAgendaSetParams{Rooms: parseRoomSpecs([]string{"kitchen:daily"})}); err != nil {
		t.Fatal(err)
	}
	if len(fake.Calls) != 1 || fake.Calls[0].Method != myhome.VacuumAgendaSet {
		t.Fatalf("calls = %+v", fake.Calls)
	}
}

func TestPrintAgenda(t *testing.T) {
	cleaned := cliNow.Add(-50 * time.Hour)
	attempt := cliNow.Add(-2 * time.Hour)
	until := cliNow.Add(10 * time.Hour)
	res := &myhome.VacuumAgendaResult{Enabled: false, Rooms: []myhome.VacuumAgendaRoom{
		{RoomID: "kitchen", Cadence: "daily", InSession: true, Order: 1, Areas: 1},
		{RoomID: "lounge", Cadence: "rotation", InSession: true, Order: 2, Areas: 1, LastCleanedAt: &cleaned, MedianMinutes: 25,
			LastAttemptAt: &attempt, LastAttemptOutcome: "interrupted"},
		{RoomID: "garage", Cadence: "rotation", Skip: myhome.VacuumSkipNoArea},
		{RoomID: "office", Cadence: "rotation", Skip: myhome.VacuumSkipSkipped, SkippedUntil: &until, Areas: 1},
	}}
	var b strings.Builder
	printAgenda(&b, res, cliNow)
	out := b.String()
	for _, want := range []string{
		"Automation: disabled", "kitchen", "never", "2 days ago", "25 min",
		"last mission interrupted 2 h ago", "no robot area assigned", "skipped until",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// The next session is listed first, in order.
	if strings.Index(out, "kitchen") > strings.Index(out, "lounge") || strings.Index(out, "lounge") > strings.Index(out, "garage") {
		t.Errorf("rooms out of order:\n%s", out)
	}
}

func TestPrintAgendaEmpty(t *testing.T) {
	var b strings.Builder
	printAgenda(&b, &myhome.VacuumAgendaResult{Rooms: []myhome.VacuumAgendaRoom{}}, cliNow)
	if !strings.Contains(b.String(), "agenda is empty") {
		t.Errorf("output = %q", b.String())
	}
}
