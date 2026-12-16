package ical

// Whole-day reading of an iCal calendar, for the day plan (#946).
//
// The agenda code in ical.go reads today's timed busy slots for
// myhome/rooms/<id>/agenda; this file is independent of it and answers a
// different question: which days, in a window starting today, are covered
// entirely by an event. An all-day booking, a multi-day holiday and a timed
// event that spans whole days all count; a timed event inside one day does not.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"sort"
	"strings"
	"time"
)

// DateLayout is the layout of the dates returned by CoveredDays.
const DateLayout = "2006-01-02"

// CoveredDays returns, sorted, the dates (DateLayout, in from's location) of
// the n days starting at from's day that are covered entirely by at least one
// event of the calendar read from r.
//
// Rules (RFC 5545):
//   - an all-day event (DTSTART;VALUE=DATE) ends at its DTEND date, exclusive;
//     without DTEND it lasts one day;
//   - a timed event covers a day only if it runs from that day's midnight (or
//     before) to the next midnight (or after);
//   - events with STATUS:CANCELLED are ignored;
//   - recurrence rules (RRULE) are not expanded: only the first occurrence
//     counts (follow-up: #966).
func CoveredDays(r io.Reader, from time.Time, n int) ([]string, error) {
	loc := from.Location()
	windowStart := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)

	covered := make(map[string]bool)
	var inEvent, cancelled bool
	var dtstart, dtend string

	endEvent := func() {
		if cancelled || dtstart == "" {
			return
		}
		start, end, err := eventSpan(dtstart, dtend, loc)
		if err != nil {
			return
		}
		for i := 0; i < n; i++ {
			dayStart := time.Date(windowStart.Year(), windowStart.Month(), windowStart.Day()+i, 0, 0, 0, 0, loc)
			dayEnd := time.Date(windowStart.Year(), windowStart.Month(), windowStart.Day()+i+1, 0, 0, 0, 0, loc)
			if !start.After(dayStart) && !end.Before(dayEnd) {
				covered[dayStart.Format(DateLayout)] = true
			}
		}
	}

	err := unfoldLines(r, func(line string) {
		switch {
		case line == "BEGIN:VEVENT":
			inEvent, cancelled = true, false
			dtstart, dtend = "", ""
		case line == "END:VEVENT":
			if inEvent {
				endEvent()
			}
			inEvent = false
		case !inEvent:
		case isProperty(line, "DTSTART"):
			dtstart = extractValue(line)
		case isProperty(line, "DTEND"):
			dtend = extractValue(line)
		case isProperty(line, "STATUS"):
			cancelled = strings.EqualFold(extractValue(line), "CANCELLED")
		}
	})
	if err != nil {
		return nil, err
	}

	days := make([]string, 0, len(covered))
	for d := range covered {
		days = append(days, d)
	}
	sort.Strings(days)
	return days, nil
}

// eventSpan returns an event's [start, end) in loc.
func eventSpan(dtstart, dtend string, loc *time.Location) (time.Time, time.Time, error) {
	start, err := parseICalTime(dtstart, loc)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	allDay := len(dtstart) == len("20060102")
	if dtend == "" {
		if allDay {
			return start, time.Date(start.Year(), start.Month(), start.Day()+1, 0, 0, 0, 0, loc), nil
		}
		return start, start, nil
	}
	end, err := parseICalTime(dtend, loc)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if end.Before(start) {
		return time.Time{}, time.Time{}, fmt.Errorf("event ends before it starts")
	}
	return start, end, nil
}

// isProperty reports whether line is the iCal property name, followed by its
// parameters (";") or its value (":"). It keeps DTSTAMP from matching DTSTART.
func isProperty(line, name string) bool {
	if !strings.HasPrefix(line, name) || len(line) == len(name) {
		return false
	}
	c := line[len(name)]
	return c == ':' || c == ';'
}

// unfoldLines calls fn for each logical iCal line: a physical line starting
// with a space or a tab continues the previous one (RFC 5545 §3.1).
func unfoldLines(r io.Reader, fn func(string)) error {
	scanner := bufio.NewScanner(r)
	var cur string
	var have bool
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if have && len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			cur += line[1:]
			continue
		}
		if have {
			fn(cur)
		}
		cur, have = line, true
	}
	if have {
		fn(cur)
	}
	return scanner.Err()
}

// FetchCoveredDays downloads an iCal URL with client (which must carry a
// timeout) and returns its CoveredDays. The URL is a secret: it is never put
// in the returned error.
func FetchCoveredDays(ctx context.Context, client *http.Client, url string, from time.Time, n int) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("ical request: invalid URL")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ical fetch failed: %w", redactURLError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ical status %d", resp.StatusCode)
	}
	return CoveredDays(resp.Body, from, n)
}

// redactURLError drops the URL from a *url.Error, which would otherwise print
// the private calendar address in the daemon log.
func redactURLError(err error) error {
	var ue *neturl.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	return err
}
