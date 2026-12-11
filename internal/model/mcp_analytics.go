package model

import "time"

// AnalyticsPeriodFilter dates are inclusive calendar dates. Leave both unset for
// the current month in TimeZone, an IANA time zone that defaults to UTC.
type AnalyticsPeriodFilter struct {
	AmountMode AmountMode
	DateFrom   time.Time
	DateTo     time.Time
	TimeZone   string
	Currency   string
	AccountIDs []string
}

type CategorizedAnalytics struct {
	AnalyticsPeriod
	Categories []CategoryStat
}

type AnalyticsPeriod struct {
	DateFrom time.Time
	DateTo   time.Time
	TimeZone string
	Currency string
}

type IncomeSummary struct {
	CategorizedAnalytics
	Income               float64
	IncomeMissingAmounts int
}

type TagBreakdown struct {
	AnalyticsPeriod
	Type TransactionType
	Tags []TagStat
}

type CashFlow struct {
	AnalyticsPeriod
	Interval AnalyticsInterval
	Buckets  []AnalyticsBucket
}

type TotalBalanceFilter struct {
	AccountIDs    []string
	AccountKinds  []AccountKind
	AmountMode    AmountMode
	Currency      string
	IncludeShared bool
}

type TotalBalance struct {
	AmountMode AmountMode
	AccountIDs []string
	Currency   string
	Balance    float64
}
