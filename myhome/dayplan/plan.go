// Package dayplan computes and publishes the day plan (#946): the day type of
// the house and of each room, for today and the next days.
//
// Inputs, highest priority first:
//
//  1. the optional house away calendar: a day it covers entirely is "away"
//     for the house and every room;
//  2. room booking calendars: a day a room's calendar covers entirely (an
//     all-day booking) makes that room "home-office"; the rest of the house
//     keeps the weekday type;
//  3. the weekday defaults (work-day / day-off).
package dayplan

import (
	"time"

	"github.com/asnowfix/home-automation/internal/myhome"
	"github.com/asnowfix/home-automation/myhome/ical"
)

// PlanDays is the number of days in a plan: today and the next 7 days.
const PlanDays = 8

// Inputs are what Compute combines. Date sets use ical.DateLayout keys.
type Inputs struct {
	// Weekday returns the default day type of a weekday.
	Weekday func(time.Weekday) myhome.DayType
	// Away holds the dates covered by the house away calendar; nil or empty
	// when there is none or it has never been fetched.
	Away map[string]bool
	// Rooms lists every room of the plan.
	Rooms []string
	// Bookings holds, per room, the dates covered by its booking calendar.
	Bookings map[string]map[string]bool
}

// Compute returns the plan of PlanDays days starting at from's day, in from's
// location. It is a pure function.
func Compute(from time.Time, in Inputs) []myhome.DayPlanDay {
	loc := from.Location()
	days := make([]myhome.DayPlanDay, 0, PlanDays)
	for i := 0; i < PlanDays; i++ {
		d := time.Date(from.Year(), from.Month(), from.Day()+i, 0, 0, 0, 0, loc)
		date := d.Format(ical.DateLayout)

		house := myhome.DayPlanEntry{DayType: in.Weekday(d.Weekday()), Source: myhome.DayPlanSourceWeekday}
		if in.Away[date] {
			house = myhome.DayPlanEntry{DayType: myhome.DayTypeAway, Source: myhome.DayPlanSourceAway}
		}

		day := myhome.DayPlanDay{Date: date, House: house}
		if len(in.Rooms) > 0 {
			day.Rooms = make(map[string]myhome.DayPlanEntry, len(in.Rooms))
		}
		for _, room := range in.Rooms {
			entry := house
			if house.Source != myhome.DayPlanSourceAway && in.Bookings[room][date] {
				entry = myhome.DayPlanEntry{DayType: myhome.DayTypeHomeOffice, Source: myhome.DayPlanSourceBooking}
			}
			day.Rooms[room] = entry
		}
		days = append(days, day)
	}
	return days
}

// DefaultWeekday is the built-in weekday default used when none is stored:
// day-off on Saturday and Sunday, work-day otherwise (same as the rooms
// service).
func DefaultWeekday(wd time.Weekday) myhome.DayType {
	if wd == time.Saturday || wd == time.Sunday {
		return myhome.DayTypeDayOff
	}
	return myhome.DayTypeWorkDay
}
