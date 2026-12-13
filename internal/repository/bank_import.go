package repository

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/co-wallet/backend/internal/db"
	"github.com/co-wallet/backend/internal/model"
)

type BankImportRepository struct {
	db db.DBTX
}

func NewBankImportRepository(pool *pgxpool.Pool) *BankImportRepository {
	return &BankImportRepository{db: pool}
}

func (r *BankImportRepository) WithTx(tx pgx.Tx) *BankImportRepository {
	return &BankImportRepository{db: tx}
}

// Candidates reads saved transactions and package proposals in one snapshot so
// confirming a draft concurrently cannot move an operation between the reads.
func (r *BankImportRepository) Candidates(ctx context.Context, userID, existingPackageID string, accountIDs []string, dates []time.Time, identities []string) ([]model.BankImportCandidate, error) {
	rows, err := r.db.Query(ctx, `
		WITH available_accounts AS (
			SELECT a.id FROM accounts a
			WHERE a.deleted_at IS NULL AND (a.owner_id = $1 OR EXISTS (
				SELECT FROM account_members m WHERE m.account_id = a.id AND m.user_id = $1
			))
		), draft_rows AS (
			SELECT d.id AS package_id, p AS proposal, p->'After' AS snapshot,
				CASE WHEN d.source = $6 THEN p#>'{Change,Diagnostics}' ELSE NULL END AS diagnostics
			FROM transaction_draft_packages d
			CROSS JOIN LATERAL jsonb_array_elements(d.proposals) AS p
			WHERE d.author_id = $1 AND p->>'Kind' = 'create' AND (
				(d.applied_at IS NULL AND d.rejected_at IS NULL AND p->>'Status' = 'pending' AND d.id IS DISTINCT FROM NULLIF($2, '')::uuid)
				OR (p->>'Status' = 'applied' AND d.source = $6)
			)
		)
		SELECT t.id::text, '', '', t.account_id::text, COALESCE(t.to_account_id::text, ''),
			t.date, t.type, t.amount, COALESCE(t.to_amount, 0), t.currency, COALESCE(t.description, ''), NULL::jsonb
		FROM transactions t
		JOIN accounts a ON a.id = t.account_id AND a.deleted_at IS NULL
		WHERE t.account_id = ANY($3::uuid[]) AND t.date = ANY($4::date[])
			AND (t.account_id IN (SELECT id FROM available_accounts) OR t.to_account_id IN (SELECT id FROM available_accounts))
		UNION ALL
		SELECT d.proposal->>'AppliedTransactionID', d.package_id::text, d.proposal->>'ID', a.id::text,
			COALESCE(d.snapshot->>'ToAccountID', ''), left(d.snapshot->>'Date', 10)::date,
			d.snapshot->>'Type', (d.snapshot->>'Amount')::numeric,
			COALESCE((d.snapshot->>'ToAmount')::numeric, 0), d.snapshot->>'Currency',
			COALESCE(d.snapshot->>'Description', ''), d.diagnostics
		FROM draft_rows d
		JOIN accounts a ON a.id = (d.snapshot->>'AccountID')::uuid AND a.deleted_at IS NULL
		LEFT JOIN transactions t ON t.id = NULLIF(d.proposal->>'AppliedTransactionID', '')::uuid
		WHERE (a.id = ANY($3::uuid[]) OR d.diagnostics->>'sourceRowKey' = ANY($5::text[])
			OR d.diagnostics->>'bankOperationKey' = ANY($5::text[]))
			AND (a.id IN (SELECT id FROM available_accounts) OR (d.snapshot->>'ToAccountID')::uuid IN (SELECT id FROM available_accounts))
			AND (
				(d.proposal->>'Status' = 'pending' AND (left(d.snapshot->>'Date', 10)::date = ANY($4::date[])
					OR d.diagnostics->>'bankOperationKey' = ANY($5::text[]) OR d.diagnostics->>'screenshotRowKey' = ANY($5::text[])
					OR d.diagnostics->>'sourceRowKey' = ANY($5::text[])))
				OR (d.proposal->>'Status' = 'applied' AND (t.id IS NULL OR t.account_id IN (SELECT id FROM available_accounts)
					OR t.to_account_id IN (SELECT id FROM available_accounts)))
			)
			AND (d.proposal->>'Status' = 'pending' OR d.diagnostics->>'bankOperationKey' = ANY($5::text[])
				OR d.diagnostics->>'screenshotRowKey' = ANY($5::text[]) OR d.diagnostics->>'sourceRowKey' = ANY($5::text[]))
		ORDER BY 1, 2, 3`, userID, existingPackageID, accountIDs, dates, identities, model.BankImportDraftSource)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[model.BankImportCandidate])
}
