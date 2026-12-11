package ical

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// 2030-01-12 is a Saturday; the window is 12..19 January (8 days).
var daysFrom = time.Date(2030, 1, 12, 7, 30, 0, 0, time.UTC)

func coveredFromFile(t *testing.T, name string) []string {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer f.Close()
	days, err := CoveredDays(f, daysFrom, 8)
	if err != nil {
		t.Fatalf("CoveredDays: %v", err)
	}
	return days
}

func TestCoveredDays_AllDayBooking(t *testing.T) {
	// One all-day booking (with a folded DTEND), one timed slot that does not
	// cover a whole day, one cancelled booking.
	got := coveredFromFile(t, "booking-allday.ics")
	want := []string{"2030-01-14"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCoveredDays_MultiDayAway(t *testing.T) {
	// 17..20 all-day (DTEND 21 exclusive; 20 is outside the window), plus a
	// timed trip 12 18:00 -> 14 08:00 that covers only the 13th entirely.
	got := coveredFromFile(t, "away-multiday.ics")
	want := []string{"2030-01-13", "2030-01-17", "2030-01-18", "2030-01-19"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCoveredDays_Inline(t *testing.T) {
	tests := []struct {
		name  string
		event string
		want  []string
	}{
		{"all-day without DTEND lasts one day", "DTSTART;VALUE=DATE:20300115", []string{"2030-01-15"}},
		{"before the window", "DTSTART;VALUE=DATE:20300101\r\nDTEND;VALUE=DATE:20300110", []string{}},
		{"starts before, ends inside", "DTSTART;VALUE=DATE:20300110\r\nDTEND;VALUE=DATE:20300114", []string{"2030-01-12", "2030-01-13"}},
		{"timed whole day", "DTSTART:20300115T000000Z\r\nDTEND:20300116T000000Z", []string{"2030-01-15"}},
		{"timed almost whole day", "DTSTART:20300115T000100Z\r\nDTEND:20300116T000000Z", []string{}},
		{"timed without DTEND", "DTSTART:20300115T000000Z", []string{}},
		{"end before start ignored", "DTSTART;VALUE=DATE:20300116\r\nDTEND;VALUE=DATE:20300115", []string{}},
		{"unparseable ignored", "DTSTART:tomorrow", []string{}},
		{"DTSTAMP is not DTSTART", "DTSTAMP:20300115T000000Z", []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cal := "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\n" + tt.event + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
			got, err := CoveredDays(strings.NewReader(cal), daysFrom, 8)
			if err != nil {
				t.Fatalf("CoveredDays: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFetchCoveredDays(t *testing.T) {
	body, err := os.ReadFile("testdata/booking-allday.ics")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/secret-token/basic.ics" {
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	client := &http.Client{Timeout: 2 * time.Second}

	got, err := FetchCoveredDays(context.Background(), client, srv.URL+"/secret-token/basic.ics", daysFrom, 8)
	if err != nil {
		t.Fatalf("FetchCoveredDays: %v", err)
	}
	if !reflect.DeepEqual(got, []string{"2030-01-14"}) {
		t.Errorf("got %v", got)
	}

	if _, err := FetchCoveredDays(context.Background(), client, srv.URL+"/secret-token/missing.ics", daysFrom, 8); err == nil {
		t.Error("expected an error on 404")
	}
}

func TestFetchCoveredDays_TimeoutAndRedaction(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block
	}))
	defer srv.Close()
	defer close(block)

	client := &http.Client{Timeout: 50 * time.Millisecond}
	start := time.Now()
	_, err := FetchCoveredDays(context.Background(), client, srv.URL+"/secret-token/x.ics", daysFrom, 8)
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("fetch did not honour the client timeout")
	}
	if strings.Contains(err.Error(), "secret-token") {
		t.Errorf("error leaks the calendar URL: %v", err)
	}
}
