package model

import "time"

// ExpenseSummaryFilter dates are inclusive calendar dates. Leave both unset for
// the current month in TimeZone, an IANA time zone that defaults to UTC.
type ExpenseSummaryFilter struct {
	DateFrom   time.Time
	DateTo     time.Time
	TimeZone   string
	Currency   string
	AccountIDs []string
}

type ExpenseSummary struct {
	DateFrom   time.Time
	DateTo     time.Time
	TimeZone   string
	Currency   string
	Categories []CategoryStat
}
