package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

const transactionEditTool = "prepare_transaction_edit"

type mcpTransactionEdit struct {
	mcpDraftLink
	Source    string
	Proposals []struct {
		ID            string
		Before, After mcpEditSnapshot
	}
}

type mcpEditSnapshot struct {
	ID, Type, Description, AccountID, CategoryID, CategoryName, Currency string
	ToAccountID, ToCurrency, DefaultCurrency                             string
	Date                                                                 time.Time
	Amount, ToAmount, DefaultCurrencyAmount, UserShareAmount             float64
	Tags                                                                 []struct{ Name string }
}

func TestMCPTransactionEditThroughConfirmation(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	oldCategory := f.editTestCategory(t, "Groceries", "expense")
	newCategory := f.editTestCategory(t, "Coffee", "expense")
	row := draftNewTransaction(f.shared, 40)
	row["description"], row["categoryId"] = "Old receipt", oldCategory
	row["tags"], row["defaultCurrency"], row["defaultCurrencyAmount"] = []string{"receipt"}, "EUR", 13.75
	var original, other testDraftTransaction
	f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, row, http.StatusCreated, &original)
	f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, row, http.StatusCreated, &other)
	args := map[string]any{"transactionId": original.ID, "description": "Coffee receipt", "categoryId": newCategory, "amount": 50.12}
	prepared := callFinancialMCP[mcpTransactionEdit](t, session, transactionEditTool, args)
	require.Equal(t, "https://wallet.example/transaction-draft-packages/"+prepared.PackageID, prepared.ReviewURL)
	require.Equal(t, "transaction_edit", prepared.Source)
	require.Len(t, prepared.Proposals, 1)
	p := prepared.Proposals[0]
	require.Equal(t, original.ID, p.Before.ID)
	require.Equal(t, "Old receipt", p.Before.Description)
	require.Equal(t, oldCategory, p.Before.CategoryID)
	require.Equal(t, "Groceries", p.Before.CategoryName)
	require.Equal(t, 40.0, p.Before.Amount)
	require.Equal(t, 20.0, p.Before.UserShareAmount)
	changed := p.Before
	changed.Description, changed.CategoryID, changed.CategoryName, changed.Amount, changed.UserShareAmount = "Coffee receipt", newCategory, "Coffee", 50.12, 25.06
	require.Equal(t, changed, p.After)
	require.Equal(t, prepared, callFinancialMCP[mcpTransactionEdit](t, session, transactionEditTool, args))
	require.Len(t, callFinancialMCP[mcpDraftHistory](t, session, listDraftsTool, map[string]any{}).Drafts, 1)
	var saved testDraftTransaction
	f.call(t, http.MethodGet, "/api/transactions/"+original.ID, f.ownerToken, nil, http.StatusOK, &saved)
	require.Equal(t, original, saved)
	require.Equal(t, 2, f.count(t))

	path := draftPath + "/" + prepared.PackageID
	var draft, applied testDraft
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &draft)
	require.Equal(t, &original.Revision, draft.Proposals[0].ExpectedRevision)
	require.Equal(t, "Groceries", draft.Proposals[0].Before.CategoryName)
	require.Equal(t, "Coffee", draft.Proposals[0].After.CategoryName)
	confirm := confirmDraftBody(draft, 0)
	f.call(t, http.MethodPost, path+"/confirm", f.mcp, confirm, http.StatusUnauthorized, nil)
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirm, http.StatusOK, &applied)
	require.Equal(t, original.ID, applied.Proposals[0].AppliedTransactionID)
	var repeated testDraft
	f.call(t, http.MethodPost, path+"/confirm", f.otherToken, confirm, http.StatusOK, &repeated)
	require.Equal(t, applied, repeated)
	current := callFinancialMCP[json.RawMessage](t, session, getTransactionTool, map[string]any{"transactionId": original.ID})
	var result mcpEditSnapshot
	require.NoError(t, json.Unmarshal(current, &result))
	require.Equal(t, changed, result)
	f.call(t, http.MethodGet, "/api/transactions/"+other.ID, f.ownerToken, nil, http.StatusOK, &saved)
	require.Equal(t, other, saved)
	require.Equal(t, 2, f.count(t))
}

func TestMCPTransactionEditUsesNativeTransferAmounts(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	var eur string
	require.NoError(t, f.pool.QueryRow(t.Context(), `INSERT INTO accounts(owner_id,name,access_mode,currency,initial_balance_date)
		VALUES ($1,'EUR','personal','EUR','2026-01-01') RETURNING id`, f.ownerID).Scan(&eur))
	for _, test := range []struct {
		name, destination, currency string
		credited                    float64
	}{
		{"same currency", f.personal, "RUB", 120.1234},
		{"cross currency", eur, "EUR", 0.95},
	} {
		t.Run(test.name, func(t *testing.T) {
			row := draftNewTransaction(f.shared, 100)
			row["type"], row["toAccountId"] = "transfer", test.destination
			if test.currency == "EUR" {
				row["toAmount"] = test.credited
			}
			var tx testDraftTransaction
			f.call(t, http.MethodPost, "/api/transactions", f.ownerToken, row, http.StatusCreated, &tx)
			args := map[string]any{"transactionId": tx.ID, "amount": 120.1234}
			prepared := callFinancialMCP[mcpTransactionEdit](t, session, transactionEditTool, args)
			after := prepared.Proposals[0].After
			require.Equal(t, 120.1234, after.Amount)
			require.Equal(t, test.destination, after.ToAccountID)
			require.Equal(t, test.currency, after.ToCurrency)
			require.Equal(t, test.credited, after.ToAmount)
			path := draftPath + "/" + prepared.PackageID
			var draft testDraft
			f.call(t, http.MethodGet, path, f.ownerToken, nil, http.StatusOK, &draft)
			f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, confirmDraftBody(draft, 0), http.StatusOK, nil)
			current := callFinancialMCP[mcpEditSnapshot](t, session, getTransactionTool, map[string]any{"transactionId": tx.ID})
			require.Equal(t, after, current)
		})
	}
}

func (f draftTestFixture) editTestCategory(t *testing.T, name, kind string) string {
	t.Helper()
	var id string
	require.NoError(t, f.pool.QueryRow(t.Context(), `INSERT INTO categories(user_id,name,type)
		VALUES ($1,$2,$3) RETURNING id`, f.ownerID, name, kind).Scan(&id))
	return id
}

func TestMCPTransactionEditRejectsInvalidAndUnavailable(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	shared := f.createTransaction(t, f.shared, 10)
	private := f.createTransaction(t, f.personal, 11)
	income := f.editTestCategory(t, "Salary", "income")
	for _, test := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"description": "ambiguous"}, "transactionId"},
		{map[string]any{"transactionId": "two receipts", "description": "ambiguous"}, "transactionId"},
		{map[string]any{"transactionId": shared.ID}, "at least one"},
		{map[string]any{"transactionId": shared.ID, "amount": 0}, "positive"},
		{map[string]any{"transactionId": shared.ID, "amount": 0.00001}, "precision"},
		{map[string]any{"transactionId": shared.ID, "categoryId": "wrong"}, "categoryId"},
		{map[string]any{"transactionId": shared.ID, "categoryId": uuid.NewString()}, "category is unavailable"},
		{map[string]any{"transactionId": shared.ID, "categoryId": income}, "category type mismatch"},
		{map[string]any{"transactionId": shared.ID, "description": "invalid\x00text"}, "description"},
		{map[string]any{"transactionId": shared.ID, "description": "invalid", "accountId": f.personal}, "unavailable"},
		{map[string]any{"transactionId": private.ID, "description": "private"}, "unavailable"},
		{map[string]any{"transactionId": uuid.NewString(), "description": "missing"}, "unavailable"},
	} {
		rejectFinancialMCP(t, session, transactionEditTool, test.args, test.want)
	}
	f.call(t, http.MethodPost, draftPath, f.otherToken, map[string]any{"source": "transaction_edit", "proposals": []map[string]any{
		{"transactionId": shared.ID, "update": map[string]any{"description": "custom source"}},
	}}, http.StatusBadRequest, nil)
	require.Empty(t, callFinancialMCP[mcpDraftHistory](t, session, listDraftsTool, map[string]any{}).Drafts)
}

func TestMCPTransactionEditReusesOnlyMatchingOpenDraft(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.ownerID)
	tx := f.createTransaction(t, f.shared, 10)
	args := map[string]any{"transactionId": tx.ID, "description": "Receipt"}
	const workers = 4
	results := make([]*mcp.CallToolResult, workers)
	errors := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			results[i], errors[i] = session.CallTool(t.Context(), &mcp.CallToolParams{Name: transactionEditTool, Arguments: args})
		})
	}
	wg.Wait()
	for i := range workers {
		require.NoError(t, errors[i])
		require.False(t, results[i].IsError, "%v", results[i].Content)
		require.Equal(t, results[0].StructuredContent, results[i].StructuredContent)
	}
	first := callFinancialMCP[mcpTransactionEdit](t, session, transactionEditTool, args)
	require.Len(t, callFinancialMCP[mcpDraftHistory](t, session, listDraftsTool, map[string]any{}).Drafts, 1)
	different := callFinancialMCP[mcpTransactionEdit](t, session, transactionEditTool, map[string]any{"transactionId": tx.ID, "description": "Different"})
	require.NotEqual(t, first.PackageID, different.PackageID)
	path := draftPath + "/" + first.PackageID
	var draft testDraft
	f.call(t, http.MethodGet, path, f.ownerToken, nil, http.StatusOK, &draft)
	f.call(t, http.MethodPatch, "/api/transactions/"+tx.ID, f.ownerToken, map[string]any{"amount": 22}, http.StatusOK, nil)
	stale := f.call(t, http.MethodPost, path+"/confirm", f.ownerToken, confirmDraftBody(draft, 0), http.StatusConflict, nil)
	require.Contains(t, stale.Body.String(), `"reason":"stale_transaction"`)
	newRevision := callFinancialMCP[mcpTransactionEdit](t, session, transactionEditTool, args)
	require.NotEqual(t, first.PackageID, newRevision.PackageID)
	require.Equal(t, 22.0, newRevision.Proposals[0].Before.Amount)
	newPath := draftPath + "/" + newRevision.PackageID
	f.call(t, http.MethodGet, newPath, f.ownerToken, nil, http.StatusOK, &draft)
	f.call(t, http.MethodPost, newPath+"/confirm", f.ownerToken, confirmDraftBody(draft, 0), http.StatusOK, nil)
	finalized := callFinancialMCP[mcpTransactionEdit](t, session, transactionEditTool, args)
	require.NotEqual(t, newRevision.PackageID, finalized.PackageID)
}

func TestMCPTransactionEditBlocksConcurrentAccessRevocation(t *testing.T) {
	f := newDraftTestFixture(t)
	session := connectFinancialMCP(t, f, f.otherID)
	before := f.createTransaction(t, f.shared, 10)
	args := map[string]any{"transactionId": before.ID, "amount": 20}
	prepared := callFinancialMCP[mcpTransactionEdit](t, session, transactionEditTool, args)
	path := draftPath + "/" + prepared.PackageID
	var draft testDraft
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &draft)
	body, err := json.Marshal(confirmDraftBody(draft, 0))
	require.NoError(t, err)
	revocation, err := f.pool.Begin(t.Context())
	require.NoError(t, err)
	defer func() {
		if err := revocation.Rollback(context.WithoutCancel(t.Context())); !errors.Is(err, pgx.ErrTxClosed) {
			require.NoError(t, err)
		}
	}()
	revocationPID := int32(revocation.Conn().PgConn().PID())
	_, err = revocation.Exec(t.Context(), "DELETE FROM account_members WHERE account_id=$1 AND user_id=$2", f.shared, f.otherID)
	require.NoError(t, err)
	confirmed := make(chan struct {
		code int
		body string
	}, 1)
	go func() {
		response := f.request(http.MethodPost, path+"/confirm", f.otherToken, body)
		confirmed <- struct {
			code int
			body string
		}{response.Code, response.Body.String()}
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := f.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND query LIKE '%FROM account_members%FOR SHARE%'
			AND $1 = ANY(pg_blocking_pids(pid)))`, revocationPID).Scan(&waiting)
		return err == nil && waiting
	}, 3*time.Second, 10*time.Millisecond)
	require.NoError(t, revocation.Commit(t.Context()))
	select {
	case result := <-confirmed:
		require.Equal(t, http.StatusConflict, result.code, result.body)
		require.Contains(t, result.body, `"reason":"access_changed"`)
	case <-time.After(3 * time.Second):
		t.Fatal("confirmation did not finish after revocation")
	}
	hidden := f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusOK, &draft)
	require.Contains(t, hidden.Body.String(), `"conflict":"access_changed"`)
	require.NotContains(t, hidden.Body.String(), before.ID)
	rejectFinancialMCP(t, session, transactionEditTool, args, "unavailable")
	require.Len(t, callFinancialMCP[mcpDraftHistory](t, session, listDraftsTool, map[string]any{}).Drafts, 1)
	var saved testDraftTransaction
	f.call(t, http.MethodGet, "/api/transactions/"+before.ID, f.ownerToken, nil, http.StatusOK, &saved)
	require.Equal(t, before, saved)
}
