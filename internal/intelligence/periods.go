package intelligence

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/fiston-user/payments/internal/fx"
)

var tzCache sync.Map // map[string]*time.Location

// PeriodPreset identifies standard financial reporting calendar windows.
type PeriodPreset string

const (
	PeriodToday           PeriodPreset = "today"
	PeriodYesterday       PeriodPreset = "yesterday"
	PeriodCurrentWeek     PeriodPreset = "current_week"
	PeriodPreviousWeek    PeriodPreset = "previous_week"
	PeriodCurrentMonth    PeriodPreset = "current_month"
	PeriodPreviousMonth   PeriodPreset = "previous_month"
	PeriodCurrentQuarter  PeriodPreset = "current_quarter"
	PeriodPreviousQuarter PeriodPreset = "previous_quarter"
	PeriodCurrentYear     PeriodPreset = "current_year"
	PeriodPreviousYear    PeriodPreset = "previous_year"
	PeriodCustom          PeriodPreset = "custom"
)

// ReportingWindow defines a half-open [StartUTC, EndUTC) window resolved in Timezone.
type ReportingWindow struct {
	Preset     PeriodPreset `json:"preset"`
	Timezone   string       `json:"timezone"`
	StartUTC   time.Time    `json:"start_utc"`
	EndUTC     time.Time    `json:"end_utc"`
	StartLocal string       `json:"start_local"`
	EndLocal   string       `json:"end_local"`
	DaysCount  int          `json:"days_count"`
}

// ComparisonMetric represents a deterministic comparison between two periods without NaN/Inf.
type ComparisonMetric struct {
	CurrentMinor      int64    `json:"current_minor"`
	PreviousMinor     int64    `json:"previous_minor"`
	AbsoluteDiffMinor int64    `json:"absolute_diff_minor"`
	PercentageDiff    *float64 `json:"percentage_diff"`
	PercentageDiffBps *int64   `json:"percentage_diff_bps"`
	TrendDirection    string   `json:"trend_direction"` // up, down, flat, insufficient_data
	InsufficientData  bool     `json:"insufficient_data"`
	Note              string   `json:"note,omitempty"`
}

// ValidateTimezone loads and caches an IANA timezone cleanly or defaults to UTC when empty.
func ValidateTimezone(tz string) (*time.Location, string, error) {
	trimmed := strings.TrimSpace(tz)
	if trimmed == "" || strings.EqualFold(trimmed, "UTC") {
		return time.UTC, "UTC", nil
	}
	if v, ok := tzCache.Load(trimmed); ok {
		return v.(*time.Location), trimmed, nil
	}
	loc, err := time.LoadLocation(trimmed)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %s", ErrInvalidTimezone, trimmed)
	}
	tzCache.Store(trimmed, loc)
	return loc, trimmed, nil
}

// ResolveReportingWindow computes [StartUTC, EndUTC) accurately across variable month lengths,
// leap years, financial-year boundaries, and DST transitions in the user's reporting timezone.
func ResolveReportingWindow(
	now time.Time,
	preset PeriodPreset,
	tzName string,
	fiscalStartMonth int,
	customFrom, customTo *time.Time,
) (ReportingWindow, error) {
	if fiscalStartMonth < 1 || fiscalStartMonth > 12 {
		fiscalStartMonth = 1
	}
	loc, cleanTZ, err := ValidateTimezone(tzName)
	if err != nil {
		return ReportingWindow{}, err
	}
	if preset == "" {
		preset = PeriodCurrentMonth
	}

	localNow := now.In(loc)
	y, m, d := localNow.Date()
	startOfToday := time.Date(y, m, d, 0, 0, 0, 0, loc)

	var startLocal, endLocal time.Time
	switch preset {
	case PeriodToday:
		startLocal = startOfToday
		endLocal = time.Date(y, m, d+1, 0, 0, 0, 0, loc)
	case PeriodYesterday:
		startLocal = time.Date(y, m, d-1, 0, 0, 0, 0, loc)
		endLocal = startOfToday
	case PeriodCurrentWeek:
		offset := (int(localNow.Weekday()) + 6) % 7 // Monday = 0 .. Sunday = 6 (ISO week)
		startLocal = time.Date(y, m, d-offset, 0, 0, 0, 0, loc)
		sy, sm, sd := startLocal.Date()
		endLocal = time.Date(sy, sm, sd+7, 0, 0, 0, 0, loc)
	case PeriodPreviousWeek:
		offset := (int(localNow.Weekday()) + 6) % 7
		endLocal = time.Date(y, m, d-offset, 0, 0, 0, 0, loc)
		ey, em, ed := endLocal.Date()
		startLocal = time.Date(ey, em, ed-7, 0, 0, 0, 0, loc)
	case PeriodCurrentMonth:
		startLocal = time.Date(y, m, 1, 0, 0, 0, 0, loc)
		endLocal = time.Date(y, m+1, 1, 0, 0, 0, 0, loc)
	case PeriodPreviousMonth:
		endLocal = time.Date(y, m, 1, 0, 0, 0, 0, loc)
		startLocal = time.Date(y, m-1, 1, 0, 0, 0, 0, loc)
	case PeriodCurrentQuarter:
		qStartMonth := fiscalQuarterStart(int(m), fiscalStartMonth)
		qYear := y
		if qStartMonth > int(m) {
			qYear--
		}
		startLocal = time.Date(qYear, time.Month(qStartMonth), 1, 0, 0, 0, 0, loc)
		endLocal = time.Date(qYear, time.Month(qStartMonth)+3, 1, 0, 0, 0, 0, loc)
	case PeriodPreviousQuarter:
		qStartMonth := fiscalQuarterStart(int(m), fiscalStartMonth)
		qYear := y
		if qStartMonth > int(m) {
			qYear--
		}
		endLocal = time.Date(qYear, time.Month(qStartMonth), 1, 0, 0, 0, 0, loc)
		startLocal = time.Date(qYear, time.Month(qStartMonth)-3, 1, 0, 0, 0, 0, loc)
	case PeriodCurrentYear:
		fyYear := y
		if int(m) < fiscalStartMonth {
			fyYear--
		}
		startLocal = time.Date(fyYear, time.Month(fiscalStartMonth), 1, 0, 0, 0, 0, loc)
		endLocal = time.Date(fyYear+1, time.Month(fiscalStartMonth), 1, 0, 0, 0, 0, loc)
	case PeriodPreviousYear:
		fyYear := y
		if int(m) < fiscalStartMonth {
			fyYear--
		}
		endLocal = time.Date(fyYear, time.Month(fiscalStartMonth), 1, 0, 0, 0, 0, loc)
		startLocal = time.Date(fyYear-1, time.Month(fiscalStartMonth), 1, 0, 0, 0, 0, loc)
	case PeriodCustom:
		if customFrom == nil || customTo == nil || !customTo.After(*customFrom) {
			return ReportingWindow{}, fmt.Errorf("%w: custom period requires from < to", ErrInvalidDateRange)
		}
		startLocal = customFrom.In(loc)
		endLocal = customTo.In(loc)
	default:
		return ReportingWindow{}, fmt.Errorf("%w: unknown preset %q", ErrInvalidDateRange, preset)
	}

	startUTC := startLocal.UTC()
	endUTC := endLocal.UTC()
	days := int(math.Ceil(endUTC.Sub(startUTC).Hours() / 24.0))
	if days < 1 {
		days = 1
	}
	if days > MaxRangeDays {
		return ReportingWindow{}, fmt.Errorf("%w: range exceeds %d days (%d requested)", ErrInvalidDateRange, MaxRangeDays, days)
	}

	return ReportingWindow{
		Preset:     preset,
		Timezone:   cleanTZ,
		StartUTC:   startUTC,
		EndUTC:     endUTC,
		StartLocal: startLocal.Format(time.RFC3339),
		EndLocal:   endLocal.Format(time.RFC3339),
		DaysCount:  days,
	}, nil
}

// PreviousWindow returns the corresponding comparative window immediately preceding w.
func PreviousWindow(w ReportingWindow, fiscalStartMonth int) (ReportingWindow, error) {
	switch w.Preset {
	case PeriodToday:
		return ResolveReportingWindow(w.StartUTC, PeriodYesterday, w.Timezone, fiscalStartMonth, nil, nil)
	case PeriodCurrentWeek:
		return ResolveReportingWindow(w.StartUTC, PeriodPreviousWeek, w.Timezone, fiscalStartMonth, nil, nil)
	case PeriodCurrentMonth:
		return ResolveReportingWindow(w.StartUTC, PeriodPreviousMonth, w.Timezone, fiscalStartMonth, nil, nil)
	case PeriodCurrentQuarter:
		return ResolveReportingWindow(w.StartUTC, PeriodPreviousQuarter, w.Timezone, fiscalStartMonth, nil, nil)
	case PeriodCurrentYear:
		return ResolveReportingWindow(w.StartUTC, PeriodPreviousYear, w.Timezone, fiscalStartMonth, nil, nil)
	default:
		dur := w.EndUTC.Sub(w.StartUTC)
		prevFrom := w.StartUTC.Add(-dur)
		prevTo := w.StartUTC
		return ResolveReportingWindow(w.StartUTC, PeriodCustom, w.Timezone, fiscalStartMonth, &prevFrom, &prevTo)
	}
}

func fiscalQuarterStart(month, fiscalStartMonth int) int {
	offset := ((month - fiscalStartMonth) + 12) % 12
	qIdx := offset / 3
	return ((fiscalStartMonth - 1 + qIdx*3) % 12) + 1
}

// ComputeComparison compares current vs previous safely without division by zero, NaN, or Inf.
func ComputeComparison(current, previous int64, hasHistoricalData bool) ComparisonMetric {
	diff := current - previous
	out := ComparisonMetric{
		CurrentMinor:      current,
		PreviousMinor:     previous,
		AbsoluteDiffMinor: diff,
	}
	if !hasHistoricalData || previous == 0 {
		out.InsufficientData = true
		out.TrendDirection = "insufficient_data"
		if !hasHistoricalData {
			out.Note = "no baseline data recorded in comparison period"
		} else {
			out.Note = "previous period value is zero; relative percentage change is undefined"
		}
		return out
	}

	absPrev := previous
	if absPrev < 0 {
		absPrev = -absPrev
	}
	pct := math.Round((float64(diff)/float64(absPrev))*10000) / 100
	bps := (diff * 10000) / absPrev
	out.PercentageDiff = &pct
	out.PercentageDiffBps = &bps

	switch {
	case diff > 0:
		out.TrendDirection = "up"
	case diff < 0:
		out.TrendDirection = "down"
	default:
		out.TrendDirection = "flat"
	}
	return out
}

// ResolveRateBps computes a safe ratio in basis points (0..10000+), returning 0 when denominator is 0.
func ResolveRateBps(numerator, denominator int64) int64 {
	if denominator <= 0 {
		return 0
	}
	return (numerator * 10000) / denominator
}

// ConvertMinorWithRate uses Paynest's exact big.Int FX math (never float64).
func ConvertMinorWithRate(amount int64, from, to string, rateScaled int64) (int64, error) {
	if from == to {
		return amount, nil
	}
	if rateScaled <= 0 {
		return 0, fx.ErrNoRate
	}
	if amount < 0 {
		neg, err := fx.Convert(-amount, from, to, fx.Rate(rateScaled), fx.Down)
		if err != nil {
			return 0, err
		}
		return -neg, nil
	}
	return fx.Convert(amount, from, to, fx.Rate(rateScaled), fx.Down)
}
