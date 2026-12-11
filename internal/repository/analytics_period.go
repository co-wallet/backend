package repository

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/co-wallet/backend/internal/model"
)

const periodAggregates = `
	COALESCE(SUM(amount) FILTER (WHERE type = 'expense'), 0),
	COALESCE(SUM(amount) FILTER (WHERE type = 'income'), 0),
	COUNT(*) FILTER (WHERE type = 'expense' AND amount IS NULL AND raw_amount <> 0),
	COUNT(*) FILTER (WHERE type = 'income' AND amount IS NULL AND raw_amount <> 0),
	COUNT(*)`

func (r *AnalyticsRepository) PeriodTotals(ctx context.Context, f model.AnalyticsFilter) (model.AnalyticsPeriodTotals, error) {
	period, args := analyticsPeriodQuery(f)
	row := r.db.QueryRow(ctx, period+"SELECT "+periodAggregates+" FROM period", args...)
	var totals model.AnalyticsPeriodTotals
	if err := row.Scan(periodTotalsDestinations(&totals)...); err != nil {
		return model.AnalyticsPeriodTotals{}, fmt.Errorf("period query: %w", err)
	}
	return totals, nil
}

func (r *AnalyticsRepository) PeriodSeries(ctx context.Context, f model.AnalyticsFilter, interval model.AnalyticsInterval) ([]model.AnalyticsBucket, error) {
	period, args := analyticsPeriodQuery(f)
	q := fmt.Sprintf(`%s SELECT date_trunc($%d, date::timestamp)::date, %s
		FROM period GROUP BY 1 ORDER BY 1`, period, len(args)+1, periodAggregates)
	rows, err := r.db.Query(ctx, q, append(args, interval)...)
	if err != nil {
		return nil, fmt.Errorf("period series query: %w", err)
	}
	buckets, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.AnalyticsBucket, error) {
		var bucket model.AnalyticsBucket
		err := row.Scan(append([]any{&bucket.DateFrom}, periodTotalsDestinations(&bucket.AnalyticsPeriodTotals)...)...)
		return bucket, err
	})
	if err != nil {
		return nil, fmt.Errorf("read period series: %w", err)
	}
	return buckets, nil
}

func periodTotalsDestinations(t *model.AnalyticsPeriodTotals) []any {
	return []any{&t.Expenses, &t.Income, &t.ExpensesMissingAmounts, &t.IncomeMissingAmounts, &t.TransactionCount}
}

func analyticsPeriodQuery(f model.AnalyticsFilter) (string, []any) {
	args := []any{f.UserID}
	acctCond, args, idx := accountFilter(f.AccountIDs, args, 2)
	kindCond, args, idx := accountKindFilter(f.AccountKinds, args, idx)
	txCond, args, idx := transactionFilter(f, args, idx)
	q := fmt.Sprintf(`WITH period AS (
		SELECT t.date, t.type, %s AS amount, %s AS raw_amount
		FROM transactions t
		%s
		JOIN accounts a ON a.id = t.account_id
		WHERE (a.owner_id = $1 OR EXISTS (
		          SELECT 1 FROM account_members am
		          WHERE am.account_id = a.id AND am.user_id = $1))%s%s%s
		  AND a.deleted_at IS NULL
		  AND t.date >= $%d::date
		  AND t.date <= $%d::date
		  AND t.type IN ('expense','income')
	) `, transactionAmountExpr(idx, f.AmountMode), analyticsAmount(f.AmountMode),
		analyticsSharesJoin(f.AmountMode), acctCond, kindCond, txCond, idx+1, idx+2)
	return q, append(args, f.DisplayCurrency, f.DateFrom, f.DateTo)
}
