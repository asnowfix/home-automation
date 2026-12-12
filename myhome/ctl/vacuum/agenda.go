package vacuum

import (
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/asnowfix/home-automation/internal/myhome"
	"github.com/spf13/cobra"
)

// `myhome ctl vacuum agenda` (#918): the rooms the robot cleans when the house
// is empty. The daemon owns the rules (selection, validation); these commands
// only relay the vacuum.agenda.* RPC and print the result.

var (
	skipUntil string
	skipDays  int
	skipClear bool
)

var agendaCmd = &cobra.Command{
	Use:   "agenda",
	Short: "Show or edit the vacuum agenda",
	Long: `Shows the rooms the robot cleans automatically, the next session first.

A session is the daily rooms (the kitchen) not cleaned yet today, plus the next
two rotation rooms: the ones cleaned longest ago. A room's last clean is
updated only when a mission that cleaned it completes; an aborted, stuck,
stopped or interrupted mission does not count.

The automation itself is off until 'agenda enable'.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runAgenda(cmd, myhome.VacuumAgendaGet, &myhome.VacuumParams{Robot: robotFlag})
	},
}

var agendaSetCmd = &cobra.Command{
	Use:   "set <room>[:daily|:rotation] ...",
	Short: "Replace the agenda with these rooms, in this order",
	Long: `Replaces the agenda. Rooms are daemon rooms, by id or name (see 'myhome ctl room list'),
in stored order: it breaks ties between rooms cleaned at the same time. The cadence
defaults to rotation; give :daily for a room cleaned every day.

  myhome ctl vacuum agenda set kitchen:daily lounge bedroom office

Rooms that stay keep their last clean; the others are dropped from the agenda.`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		return runAgenda(cmd, myhome.VacuumAgendaSet, &myhome.VacuumAgendaSetParams{Robot: robotFlag, Rooms: parseRoomSpecs(args)})
	},
}

var agendaSkipCmd = &cobra.Command{
	Use:   "skip <room>",
	Short: "Skip a room for a while (default 24 hours), or lift the skip",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		p, err := skipParams(args[0], time.Now())
		if err != nil {
			return err
		}
		return runAgenda(cmd, myhome.VacuumAgendaSkip, p)
	},
}

func agendaEnableCmd(name string, enabled bool, short string) *cobra.Command {
	return &cobra.Command{
		Use:   name,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAgenda(cmd, myhome.VacuumAgendaEnable, &myhome.VacuumAgendaEnableParams{Robot: robotFlag, Enabled: enabled})
		},
	}
}

func init() {
	agendaCmd.AddCommand(agendaSetCmd, agendaSkipCmd,
		agendaEnableCmd("enable", true, "Let the robot clean the agenda by itself"),
		agendaEnableCmd("disable", false, "Stop the automation (the agenda is kept)"))
	agendaSkipCmd.Flags().StringVar(&skipUntil, "until", "", "skip until this time (RFC 3339, e.g. 2026-03-12T08:00:00+01:00)")
	agendaSkipCmd.Flags().IntVar(&skipDays, "days", 0, "skip for this many days")
	agendaSkipCmd.Flags().BoolVar(&skipClear, "clear", false, "lift the skip")
}

// parseRoomSpecs reads "room" or "room:cadence" arguments. Only a trailing
// :daily or :rotation is a cadence, so a room name may contain a colon.
func parseRoomSpecs(args []string) []myhome.VacuumAgendaRoomSpec {
	specs := make([]myhome.VacuumAgendaRoomSpec, 0, len(args))
	for _, a := range args {
		spec := myhome.VacuumAgendaRoomSpec{Room: a}
		for _, c := range []string{myhome.VacuumCadenceDaily, myhome.VacuumCadenceRotation} {
			if r, ok := strings.CutSuffix(a, ":"+c); ok {
				spec.Room, spec.Cadence = r, c
			}
		}
		specs = append(specs, spec)
	}
	return specs
}

// skipParams builds the vacuum.agenda.skip parameters from the flags.
func skipParams(room string, now time.Time) (*myhome.VacuumAgendaSkipParams, error) {
	p := &myhome.VacuumAgendaSkipParams{Robot: robotFlag, Room: room, Clear: skipClear}
	n := 0
	if skipUntil != "" {
		n++
	}
	if skipDays != 0 {
		n++
	}
	if skipClear {
		n++
	}
	if n > 1 {
		return nil, fmt.Errorf("give at most one of --until, --days and --clear")
	}
	switch {
	case skipUntil != "":
		t, err := time.Parse(time.RFC3339, skipUntil)
		if err != nil {
			return nil, fmt.Errorf("--until: %w (want RFC 3339, e.g. 2026-03-12T08:00:00+01:00)", err)
		}
		p.Until = t
	case skipDays < 0:
		return nil, fmt.Errorf("--days must be positive")
	case skipDays > 0:
		p.Until = now.AddDate(0, 0, skipDays)
	}
	return p, nil
}

func runAgenda(cmd *cobra.Command, verb myhome.Verb, params any) error {
	out, err := myhome.TheClient.CallE(cmd.Context(), verb, params)
	if err != nil {
		return err
	}
	res, ok := out.(*myhome.VacuumAgendaResult)
	if !ok {
		return fmt.Errorf("unexpected result type %T", out)
	}
	printAgenda(os.Stdout, res, time.Now())
	return nil
}

// printAgenda renders the agenda, the next session first, as vacuum.agenda.get orders it.
func printAgenda(w io.Writer, res *myhome.VacuumAgendaResult, now time.Time) {
	if res.Enabled {
		fmt.Fprintln(w, "Automation: enabled")
	} else {
		fmt.Fprintln(w, "Automation: disabled (see 'myhome ctl vacuum agenda enable')")
	}
	if len(res.Rooms) == 0 {
		fmt.Fprintln(w, "The agenda is empty. Set it with 'myhome ctl vacuum agenda set <room>[:daily] ...'.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NEXT\tROOM\tCADENCE\tLAST CLEANED\tTYPICAL\tSTATE")
	for _, r := range res.Rooms {
		next := "-"
		if r.InSession {
			next = fmt.Sprint(r.Order)
		}
		typical := "-"
		if r.MedianMinutes > 0 {
			typical = fmt.Sprintf("%d min", r.MedianMinutes)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", next, r.RoomID, r.Cadence, ago(r.LastCleanedAt, now), typical, agendaState(r, now))
	}
	_ = tw.Flush()
}

func agendaState(r myhome.VacuumAgendaRoom, now time.Time) string {
	var s string
	switch r.Skip {
	case myhome.VacuumSkipNoArea:
		s = "skipped: no robot area assigned (see 'vacuum rooms assign')"
	case myhome.VacuumSkipStaleArea:
		s = "skipped: its areas are stale (see 'vacuum rooms sync')"
	case myhome.VacuumSkipSkipped:
		s = "skipped"
		if r.SkippedUntil != nil {
			s += " until " + r.SkippedUntil.Local().Format("2006-01-02 15:04")
		}
	case "":
		s = "ok"
	default:
		s = r.Skip
	}
	if r.LastAttemptOutcome != "" && r.LastAttemptAt != nil &&
		(r.LastCleanedAt == nil || r.LastAttemptAt.After(*r.LastCleanedAt)) {
		s += "; last mission " + r.LastAttemptOutcome + " " + ago(r.LastAttemptAt, now)
	}
	return s
}

// ago says how long before now t was, or "never".
func ago(t *time.Time, now time.Time) string {
	if t == nil {
		return "never"
	}
	d := now.Sub(*t)
	switch {
	case d < 0:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}
