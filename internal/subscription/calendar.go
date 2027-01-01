package subscription

import (
	"fmt"
	"time"
)

// DaysInMonth returns the exact number of calendar days in (year, month) in the
// proleptic Gregorian calendar, including 100/400 century leap-year rules.
func DaysInMonth(year int, month time.Month) int {
	// Day 0 of month+1 is the last day of month.
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// ClampDay clamps anchorDay (1..31) to the last valid calendar day of (year, month).
func ClampDay(year int, month time.Month, anchorDay int) int {
	if anchorDay < 1 {
		return 1
	}
	maxDay := DaysInMonth(year, month)
	if anchorDay > maxDay {
		return maxDay
	}
	return anchorDay
}

// monthsPerPeriod returns month multiplier for calendar-month intervals, or 0 for day/week intervals.
func monthsPerPeriod(interval BillingInterval) int {
	switch interval {
	case IntervalMonthly:
		return 1
	case IntervalQuarterly:
		return 3
	case IntervalSemiAnnually:
		return 6
	case IntervalAnnually:
		return 12
	default:
		return 0
	}
}

// PeriodAt computes a billing boundary starting from original UTC anchor & anchorDay
// after advancing `periodIndex` billing intervals. Because month-based boundaries
// always derive directly from (anchor, anchorDay, totalMonths) rather than stepping
// iteratively off previously clamped dates, a 31st-of-month anchor clamps to Feb 28/29
// cleanly and restores to Mar 31 / May 31 automatically.
func PeriodAt(anchor time.Time, anchorDay int, interval BillingInterval, count int, periodIndex int) time.Time {
	a := anchor.UTC()
	if count < 1 {
		count = 1
	}
	if anchorDay < 1 || anchorDay > 31 {
		anchorDay = a.Day()
	}
	hour, minute, second, nsec := a.Hour(), a.Minute(), a.Second(), a.Nanosecond()

	if mStep := monthsPerPeriod(interval); mStep > 0 {
		totalMonths := (a.Year()*12 + int(a.Month()-1)) + periodIndex*mStep*count
		targetYear := totalMonths / 12
		targetMonth := time.Month(totalMonths%12 + 1)
		day := ClampDay(targetYear, targetMonth, anchorDay)
		return time.Date(targetYear, targetMonth, day, hour, minute, second, nsec, time.UTC)
	}

	switch interval {
	case IntervalWeekly:
		return a.AddDate(0, 0, periodIndex*7*count)
	case IntervalDaily:
		return a.AddDate(0, 0, periodIndex*count)
	default:
		return a.AddDate(0, periodIndex*count, 0)
	}
}

// NextPeriodEnd computes the deterministic end timestamp of the period starting at
// periodStart while honoring the original billing anchor & anchorDay.
func NextPeriodEnd(anchor time.Time, anchorDay int, periodStart time.Time, interval BillingInterval, count int) time.Time {
	a := anchor.UTC()
	ps := periodStart.UTC()
	if count < 1 {
		count = 1
	}
	if anchorDay < 1 || anchorDay > 31 {
		anchorDay = a.Day()
	}

	if mStep := monthsPerPeriod(interval); mStep > 0 {
		elapsedMonths := (ps.Year()-a.Year())*12 + int(ps.Month()-a.Month())
		targetTotalMonths := (a.Year()*12 + int(a.Month()-1)) + elapsedMonths + mStep*count
		targetYear := targetTotalMonths / 12
		targetMonth := time.Month(targetTotalMonths%12 + 1)
		day := ClampDay(targetYear, targetMonth, anchorDay)
		return time.Date(targetYear, targetMonth, day, a.Hour(), a.Minute(), a.Second(), a.Nanosecond(), time.UTC)
	}

	switch interval {
	case IntervalWeekly:
		return ps.AddDate(0, 0, 7*count)
	case IntervalDaily:
		return ps.AddDate(0, 0, count)
	default:
		return ps.AddDate(0, count, 0)
	}
}

// CycleIdentity returns the canonical period key and derived billing idempotency key
// for a given subscription billing cycle.
func CycleIdentity(subID string, periodStart, periodEnd time.Time, billingType BillingType) (cycleKey, idemKey string) {
	ps := periodStart.UTC().Format(time.RFC3339Nano)
	pe := periodEnd.UTC().Format(time.RFC3339Nano)
	cycleKey = fmt.Sprintf("%s|%s|%s|%s", subID, ps, pe, billingType)
	idemKey = "sub_cycle:" + cycleKey
	return cycleKey, idemKey
}

// InitialPeriod computes the initial subscription boundaries at nowUTC, returning
// anchorDay, anchorTime, periodStart, periodEnd, trialStart, trialEnd, nextBillingAt.
func InitialPeriod(now time.Time, interval BillingInterval, count, trialDays int) (
	anchorDay int, anchor time.Time, pStart, pEnd time.Time, tStart, tEnd *time.Time, nextBilling time.Time,
) {
	n := now.UTC()
	anchor = n
	anchorDay = n.Day()
	if trialDays > 0 {
		ts := n
		te := n.AddDate(0, 0, trialDays)
		return anchorDay, anchor, ts, te, &ts, &te, te
	}
	pe := PeriodAt(anchor, anchorDay, interval, count, 1)
	return anchorDay, anchor, n, pe, nil, nil, pe
}
