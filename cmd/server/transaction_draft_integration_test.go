package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/repository"
	"github.com/co-wallet/backend/internal/service"
)

const draftPath = "/api/transaction-draft-packages"

type draftTestFixture struct {
	pool                   *pgxpool.Pool
	accounts               *repository.AccountRepository
	router                 http.Handler
	ownerID, otherID       string
	ownerToken, otherToken string
	shared, personal, mcp  string
}

type testDraft struct {
	ID          string
	AuthorID    string
	Source      string
	Status      string
	Version     int64
	Diagnostics json.RawMessage
	Proposals   []struct {
		ID                   string
		Kind                 string
		Status               model.DraftProposalStatus
		Conflict             model.DraftConflictReason
		ExpectedRevision     *int64
		Diagnostics          json.RawMessage
		Before               *testDraftTransaction
		After                *testDraftTransaction
		AppliedTransactionID string
	}
}

type testDraftTransaction struct {
	ID                    string
	Amount                float64
	Revision              int64
	Description           *string
	CategoryName          string
	ExchangeRate          *float64
	DefaultCurrencyAmount *float64
	Tags                  []struct{ Name string }
	Shares                []struct{ Amount float64 }
}

func newDraftTestFixture(t *testing.T) draftTestFixture {
	t.Helper()
	pool := newMCPTestPool(t)
	owner, other := seedMCPTestUsers(t, pool)
	accounts := repository.NewAccountRepository(pool)
	users := repository.NewUserRepository(pool)
	tags := repository.NewTagRepository(pool)
	txRepo := repository.NewTransactionRepository(pool)
	auth := service.NewAuthService(users, "test-signing-key")
	connections := service.NewMCPConnectionService(repository.NewMCPConnectionRepository(pool))
	ownerTokens, err := auth.IssueTokens(model.User{ID: owner})
	require.NoError(t, err)
	otherTokens, err := auth.IssueTokens(model.User{ID: other})
	require.NoError(t, err)
	_, mcpToken, err := connections.Create(t.Context(), owner, "Read only", model.MCPScopeRead)
	require.NoError(t, err)
	shared, personal := uuid.NewString(), uuid.NewString()
	_, err = pool.Exec(t.Context(), `INSERT INTO accounts (id, owner_id, name, access_mode, currency, initial_balance_date)
		VALUES ($1, $3, 'Shared', 'shared', 'RUB', '2026-01-01'), ($2, $3, 'Private', 'personal', 'RUB', '2026-01-01')`, shared, personal, owner)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `INSERT INTO account_members (account_id, user_id, default_share)
		VALUES ($1, $3, .5), ($1, $4, .5), ($2, $3, 1)`, shared, personal, owner, other)
	require.NoError(t, err)
	drafts := service.NewTransactionDraftService(pool, txRepo, accounts, tags)
	accountSvc := service.NewAccountService(pool, accounts, users)
	transactions := service.NewTransactionService(pool, txRepo, accounts, tags)
	tagSvc := service.NewTagService(tags)
	currencySvc := service.NewCurrencyService(repository.NewCurrencyRepository(pool))
	mcpHandler := newWalletMCP(pool, "https://wallet.example/", accountSvc,
		service.NewCategoryService(repository.NewCategoryRepository(pool)), drafts, transactions, tagSvc, currencySvc)
	analytics := service.NewAnalyticsService(repository.NewAnalyticsRepository(pool))
	router := newRouter(auth, service.NewUserService(users), accountSvc, nil,
		transactions, tagSvc, analytics, currencySvc, nil, nil, accounts, nil,
		connections, drafts, mcpHandler)
	return draftTestFixture{pool, accounts, router, owner, other, ownerTokens.AccessToken, otherTokens.AccessToken, shared, personal, mcpToken}
}

func (f draftTestFixture) request(method, path, token string, data []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	return w
}

func (f draftTestFixture) call(t *testing.T, method, path, token string, data any, status int, decode any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(data)
	require.NoError(t, err)
	w := f.request(method, path, token, body)
	require.Equal(t, status, w.Code, w.Body.String())
	if decode != nil {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), decode))
	}
	return w
}

func (f draftTestFixture) count(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, f.pool.QueryRow(t.Context(), "SELECT count(*) FROM transactions").Scan(&n))
	return n
}

func draftNewTransaction(account string, amount float64) map[string]any {
	return map[string]any{
		"accountId": account, "amount": amount, "type": "expense", "currency": "RUB", "date": "2026-12-10T00:00:00Z",
	}
}

func (f draftTestFixture) createTransaction(t *testing.T, account string, amount float64) testDraftTransaction {
	t.Helper()
	var tx testDraftTransaction
	f.call(t, "POST", "/api/transactions", f.ownerToken, draftNewTransaction(account, amount), http.StatusCreated, &tx)
	return tx
}

func (f draftTestFixture) createPackage(t *testing.T, user string, rows ...map[string]any) testDraft {
	t.Helper()
	var draft testDraft
	w := f.call(t, "POST", draftPath, user, map[string]any{
		"source": "bank_import", "proposals": rows, "diagnostics": map[string]any{"matched": 2},
	}, http.StatusCreated, &draft)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	return draft
}

func confirmDraftBody(draft testDraft, rows ...int) map[string]any {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = draft.Proposals[row].ID
	}
	return map[string]any{"version": draft.Version, "proposalIds": ids}
}

func TestTransactionDraftLifecycle(t *testing.T) {
	f := newDraftTestFixture(t)
	existing := f.createTransaction(t, f.shared, 10)
	before, err := f.accounts.ListBalancesByUser(t.Context(), f.otherID, "RUB")
	require.NoError(t, err)
	draft := f.createPackage(t, f.otherToken,
		map[string]any{"create": draftNewTransaction(f.shared, 20), "diagnostics": map[string]any{"possibleDuplicate": false}},
		map[string]any{"transactionId": existing.ID, "expectedRevision": existing.Revision, "update": map[string]any{"amount": 14, "exchangeRate": 1.25}},
		map[string]any{"create": draftNewTransaction(f.shared, 30)},
		map[string]any{"create": draftNewTransaction(f.shared, 50)})
	path := draftPath + "/" + draft.ID
	require.Equal(t, f.otherID, draft.AuthorID)
	require.Equal(t, "bank_import", draft.Source)
	require.Equal(t, "draft", draft.Status)
	require.JSONEq(t, `{"matched":2}`, string(draft.Diagnostics))
	require.JSONEq(t, `{"possibleDuplicate":false}`, string(draft.Proposals[0].Diagnostics))
	require.Nil(t, draft.Proposals[0].Before)
	require.Equal(t, "create", draft.Proposals[0].Kind)
	require.Equal(t, "update", draft.Proposals[1].Kind)
	require.Equal(t, 10.0, draft.Proposals[1].Before.Amount)
	require.Equal(t, 14.0, draft.Proposals[1].After.Amount)

	f.call(t, "GET", path, f.ownerToken, nil, http.StatusNotFound, nil)
	f.call(t, "GET", path, f.mcp, nil, http.StatusUnauthorized, nil)
	f.call(t, "POST", path+"/confirm", f.ownerToken, confirmDraftBody(draft, 0), http.StatusNotFound, nil)
	f.call(t, "POST", path+"/confirm", f.mcp, confirmDraftBody(draft, 0), http.StatusUnauthorized, nil)
	f.call(t, "PATCH", path+"/proposals/"+draft.Proposals[0].ID, f.ownerToken,
		map[string]any{"version": 1, "excluded": true}, http.StatusNotFound, nil)
	f.call(t, "POST", draftPath, f.otherToken, map[string]any{"source": "bank_import",
		"proposals": []map[string]any{{"create": draftNewTransaction(f.personal, 20)}}}, http.StatusForbidden, nil)

	editPath := path + "/proposals/" + draft.Proposals[0].ID
	newValues := draftNewTransaction(f.shared, 22.0001)
	newValues["tags"] = []string{" Groceries ", "groceries"}
	var edited testDraft
	f.call(t, "PATCH", editPath, f.otherToken, map[string]any{"version": draft.Version, "create": newValues}, http.StatusOK, &edited)
	require.Len(t, edited.Proposals[0].After.Tags, 1)
	require.Equal(t, "groceries", edited.Proposals[0].After.Tags[0].Name)
	f.call(t, "POST", path+"/confirm", f.otherToken, confirmDraftBody(draft, 0), http.StatusConflict, nil)
	f.call(t, "PATCH", path+"/proposals/"+draft.Proposals[2].ID, f.otherToken,
		map[string]any{"version": edited.Version, "excluded": true}, http.StatusOK, &edited)
	require.Equal(t, model.DraftExcluded, edited.Proposals[2].Status)
	f.call(t, "POST", path+"/confirm", f.otherToken, confirmDraftBody(edited, 0, 2), http.StatusConflict, nil)
	require.Equal(t, 1, f.count(t))
	unchanged, err := f.accounts.ListBalancesByUser(t.Context(), f.otherID, "RUB")
	require.NoError(t, err)
	require.Equal(t, before, unchanged)

	var applied, repeated, fromHistory testDraft
	f.call(t, "POST", path+"/confirm", f.otherToken, confirmDraftBody(edited, 0, 1), http.StatusOK, &applied)
	f.call(t, "POST", path+"/confirm", f.otherToken, confirmDraftBody(edited, 1, 0), http.StatusOK, &repeated)
	require.Equal(t, applied, repeated)
	require.Equal(t, "applied", applied.Status)
	require.Equal(t, model.DraftApplied, applied.Proposals[0].Status)
	require.NotEmpty(t, applied.Proposals[0].AppliedTransactionID)
	newTx := applied.Proposals[0].After
	require.Len(t, newTx.Shares, 2)
	require.InDelta(t, newTx.Amount, newTx.Shares[0].Amount+newTx.Shares[1].Amount, 0.000001)
	require.Equal(t, existing.ID, applied.Proposals[1].AppliedTransactionID)
	require.Equal(t, existing.Revision+1, applied.Proposals[1].After.Revision)
	require.Equal(t, 1.25, *applied.Proposals[1].After.ExchangeRate)
	require.Equal(t, model.DraftExcluded, applied.Proposals[2].Status)
	require.Equal(t, model.DraftSkipped, applied.Proposals[3].Status)
	require.Equal(t, 2, f.count(t))
	after, err := f.accounts.ListBalancesByUser(t.Context(), f.otherID, "RUB")
	require.NoError(t, err)
	require.NotEqual(t, before, after)
	f.call(t, "GET", path, f.otherToken, nil, http.StatusOK, &fromHistory)
	require.Equal(t, applied, fromHistory)
	var history []testDraft
	f.call(t, "GET", draftPath, f.otherToken, nil, http.StatusOK, &history)
	require.Len(t, history, 1)
	require.Equal(t, applied.ID, history[0].ID)
	f.call(t, "GET", draftPath, f.ownerToken, nil, http.StatusOK, &history)
	require.Empty(t, history)
	f.call(t, "PATCH", editPath, f.otherToken, map[string]any{"version": applied.Version, "excluded": true}, http.StatusConflict, nil)
	f.call(t, "POST", path+"/confirm", f.otherToken, confirmDraftBody(applied, 3), http.StatusConflict, nil)
}

func TestTransactionDraftConflictsAreAtomic(t *testing.T) {
	f := newDraftTestFixture(t)
	existing := f.createTransaction(t, f.shared, 10)
	draft := f.createPackage(t, f.otherToken,
		map[string]any{"create": draftNewTransaction(f.shared, 20)},
		map[string]any{"transactionId": existing.ID, "update": map[string]any{"amount": 100}})
	path := draftPath + "/" + draft.ID
	var manual testDraftTransaction
	f.call(t, "PATCH", "/api/transactions/"+existing.ID, f.ownerToken,
		map[string]any{"description": "manual correction"}, http.StatusOK, &manual)
	require.Greater(t, manual.Revision, existing.Revision)
	f.call(t, "POST", draftPath, f.otherToken, map[string]any{"source": "rate_recalculation",
		"proposals": []map[string]any{{"transactionId": existing.ID, "expectedRevision": existing.Revision, "update": map[string]any{"amount": 100}}}},
		http.StatusConflict, nil)

	var latest testDraft
	f.call(t, "GET", path, f.otherToken, nil, http.StatusOK, &latest)
	require.Equal(t, model.DraftConflict, latest.Proposals[1].Status)
	require.Equal(t, model.DraftStale, latest.Proposals[1].Conflict)
	w := f.call(t, "POST", path+"/confirm", f.otherToken, confirmDraftBody(draft, 0, 1), http.StatusConflict, nil)
	require.JSONEq(t, fmt.Sprintf(`{"error":"selected proposals cannot be applied","conflicts":[{"proposalId":%q,"reason":"stale_transaction"}]}`, draft.Proposals[1].ID), w.Body.String())
	require.Equal(t, 1, f.count(t))

	_, err := f.pool.Exec(t.Context(), `DELETE FROM account_members WHERE account_id = $1 AND user_id = $2`, f.shared, f.otherID)
	require.NoError(t, err)
	var revoked testDraft
	f.call(t, "GET", path, f.otherToken, nil, http.StatusOK, &revoked)
	require.Empty(t, revoked.Diagnostics)
	require.Nil(t, revoked.Proposals[1].Before)
	require.Nil(t, revoked.Proposals[1].After)
	require.Equal(t, model.DraftAccessChanged, revoked.Proposals[1].Conflict)
	w = f.call(t, "POST", path+"/confirm", f.otherToken, confirmDraftBody(draft, 0), http.StatusConflict, nil)
	require.Contains(t, w.Body.String(), "access_changed")
	require.Equal(t, 1, f.count(t))

	_, err = f.pool.Exec(t.Context(), `INSERT INTO account_members (account_id, user_id, default_share) VALUES ($1,$2,.5)`, f.shared, f.otherID)
	require.NoError(t, err)
	f.call(t, "POST", path+"/confirm", f.otherToken, confirmDraftBody(draft, 0), http.StatusOK, &latest)
	require.Equal(t, model.DraftSkipped, latest.Proposals[1].Status)
	require.Equal(t, 2, f.count(t))
}

func TestTransactionDraftRollsBackWritesOnFailure(t *testing.T) {
	f := newDraftTestFixture(t)
	draft := f.createPackage(t, f.ownerToken,
		map[string]any{"create": draftNewTransaction(f.personal, 20)},
		map[string]any{"create": draftNewTransaction(f.personal, 30)})
	path := draftPath + "/" + draft.ID
	_, err := f.pool.Exec(t.Context(), "ALTER TABLE transactions ADD CHECK (amount <> 30)")
	require.NoError(t, err)

	f.call(t, "POST", path+"/confirm", f.ownerToken, confirmDraftBody(draft, 0, 1), http.StatusInternalServerError, nil)
	require.Zero(t, f.count(t))
	var unchanged testDraft
	f.call(t, "GET", path, f.ownerToken, nil, http.StatusOK, &unchanged)
	require.Equal(t, draft, unchanged)
}

func TestTransactionDraftConcurrentConfirmation(t *testing.T) {
	f := newDraftTestFixture(t)
	draft := f.createPackage(t, f.ownerToken,
		map[string]any{"create": draftNewTransaction(f.personal, 20)})
	path := draftPath + "/" + draft.ID + "/confirm"
	body, err := json.Marshal(confirmDraftBody(draft, 0))
	require.NoError(t, err)
	start := make(chan struct{})
	var group sync.WaitGroup
	results := make([]*httptest.ResponseRecorder, 2)
	for i := range results {
		group.Go(func() {
			<-start
			results[i] = f.request("POST", path, f.ownerToken, body)
		})
	}
	close(start)
	group.Wait()
	for _, w := range results {
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	require.JSONEq(t, results[0].Body.String(), results[1].Body.String())
	require.Equal(t, 1, f.count(t))
}

func TestTransactionDraftConcurrentManualWrite(t *testing.T) {
	f := newDraftTestFixture(t)
	existing := f.createTransaction(t, f.shared, 10)
	draft := f.createPackage(t, f.otherToken,
		map[string]any{"create": draftNewTransaction(f.shared, 20)},
		map[string]any{"transactionId": existing.ID, "update": map[string]any{"amount": 100}})
	body, err := json.Marshal(confirmDraftBody(draft, 0, 1))
	require.NoError(t, err)
	editor, err := f.pool.Begin(t.Context())
	require.NoError(t, err)
	defer func() {
		// Откат освобождает блокировку даже при падении проверки до Commit.
		_ = editor.Rollback(t.Context())
	}()
	var editorPID int32
	require.NoError(t, editor.QueryRow(t.Context(), "SELECT pg_backend_pid()").Scan(&editorPID))
	_, err = editor.Exec(t.Context(), "UPDATE transactions SET amount = 15 WHERE id = $1", existing.ID)
	require.NoError(t, err)
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		result <- f.request("POST", draftPath+"/"+draft.ID+"/confirm", f.otherToken, body)
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := f.pool.QueryRow(t.Context(), `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)) AND query LIKE '%FROM transactions WHERE id = $1 FOR UPDATE%'
		)`, editorPID).Scan(&waiting)
		return err == nil && waiting
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, editor.Commit(t.Context()))
	select {
	case w := <-result:
		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "stale_transaction")
	case <-time.After(5 * time.Second):
		t.Fatal("confirmation did not finish after writer committed")
	}
	require.Equal(t, 1, f.count(t))
	var amount float64
	require.NoError(t, f.pool.QueryRow(t.Context(), "SELECT amount FROM transactions WHERE id = $1", existing.ID).Scan(&amount))
	require.Equal(t, 15.0, amount)
}
