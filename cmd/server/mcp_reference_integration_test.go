package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	accounthandler "github.com/co-wallet/backend/internal/handler/account"
	currencyhandler "github.com/co-wallet/backend/internal/handler/currency"
)

const (
	tagsTool           = "list_tags"
	accountMembersTool = "list_account_members"
	currenciesTool     = "list_currencies"
)

func TestMCPReferenceTags(t *testing.T) {
	f := newDraftTestFixture(t)
	type tag struct {
		ID     string
		Name   string
		Hidden bool
	}
	var ownerTag, otherTag tag
	f.call(t, http.MethodPost, "/api/tags", f.ownerToken, map[string]string{"name": "Travel"}, http.StatusCreated, &ownerTag)
	f.call(t, http.MethodPost, "/api/tags", f.otherToken, map[string]string{"name": "Books"}, http.StatusCreated, &otherTag)
	for _, want := range []struct {
		id, token, hiddenID string
		tags                []tag
	}{
		{f.ownerID, f.ownerToken, ownerTag.ID, []tag{otherTag, {ID: ownerTag.ID, Name: "travel", Hidden: true}}},
		{f.otherID, f.otherToken, otherTag.ID, []tag{{ID: otherTag.ID, Name: "books", Hidden: true}, ownerTag}},
	} {
		f.call(t, http.MethodPut, "/api/tags/"+want.hiddenID+"/visibility", want.token, map[string]bool{"hidden": true}, http.StatusNoContent, nil)
		session := connectFinancialMCP(t, f, want.id)
		var web []tag
		f.call(t, http.MethodGet, "/api/tags", want.token, nil, http.StatusOK, &web)
		result := callFinancialMCP[struct{ Tags []tag }](t, session, tagsTool, nil)
		require.Equal(t, want.tags, result.Tags)
		require.Equal(t, web, result.Tags)
	}
}

func TestMCPReferenceAccountMembers(t *testing.T) {
	f := newDraftTestFixture(t)
	owner, other := connectFinancialMCP(t, f, f.ownerID), connectFinancialMCP(t, f, f.otherID)
	_, err := f.pool.Exec(t.Context(), `UPDATE account_members SET default_share = CASE WHEN user_id = $2 THEN .75 ELSE .25 END WHERE account_id = $1`, f.shared, f.ownerID)
	require.NoError(t, err)
	args := map[string]string{"accountId": f.shared}
	path := "/api/accounts/" + f.shared + "/members"
	read := func(session *mcp.ClientSession, token string) []accounthandler.MemberResponse {
		t.Helper()
		var web []accounthandler.MemberResponse
		f.call(t, http.MethodGet, path, token, nil, http.StatusOK, &web)
		result := callFinancialMCP[struct {
			Members []accounthandler.MemberResponse
		}](t, session, accountMembersTool, args)
		require.Equal(t, web, result.Members)
		return result.Members
	}
	ownerMember := accounthandler.MemberResponse{AccountID: f.shared, UserID: f.ownerID, Username: "owner", DefaultShare: .75}
	want := []accounthandler.MemberResponse{{AccountID: f.shared, UserID: f.otherID, Username: "other", DefaultShare: .25}, ownerMember}
	require.Equal(t, want, read(owner, f.ownerToken))
	require.Equal(t, want, read(other, f.otherToken))
	for _, id := range []string{f.personal, uuid.NewString()} {
		rejectFinancialMCP(t, other, accountMembersTool, map[string]string{"accountId": id}, "unavailable")
	}
	rejectFinancialMCP(t, other, accountMembersTool, map[string]string{"accountId": "invalid"}, "UUID")
	rejectFinancialMCP(t, other, accountMembersTool, map[string]string{"accountId": f.shared, "userId": f.ownerID}, "userId")

	require.NoError(t, f.accounts.RemoveMember(t.Context(), f.shared, f.otherID))
	f.call(t, http.MethodGet, path, f.otherToken, nil, http.StatusForbidden, nil)
	rejectFinancialMCP(t, other, accountMembersTool, args, "unavailable")
	require.Equal(t, []accounthandler.MemberResponse{ownerMember}, read(owner, f.ownerToken))
	require.NoError(t, f.accounts.RemoveMember(t.Context(), f.shared, f.ownerID))
	require.Equal(t, []accounthandler.MemberResponse{}, read(owner, f.ownerToken))
	require.NoError(t, f.accounts.SoftDelete(t.Context(), f.shared))
	rejectFinancialMCP(t, owner, accountMembersTool, args, "unavailable")
}

func TestMCPReferenceCurrencies(t *testing.T) {
	f := newDraftTestFixture(t)
	ctx := t.Context()
	fetched := time.Date(2026, time.December, 11, 8, 35, 0, 0, time.UTC)
	_, err := f.pool.Exec(ctx, `INSERT INTO currencies (code, name, is_active) VALUES ('GBP', 'British Pound', false)`)
	require.NoError(t, err)
	_, err = f.pool.Exec(ctx, `INSERT INTO exchange_rates (base_currency, quote_currency, rate, fetched_at)
		VALUES ('USD', 'EUR', .8, $1), ('USD', 'GBP', .75, $1), ('USD', 'XXX', 3, $1), ('EUR', 'USD', 1.25, $1)`, fetched)
	require.NoError(t, err)
	type rate struct {
		Kind, BaseCurrency, QuoteCurrency string
		Rate                              float64
		FetchedAt                         *time.Time
	}
	type currency struct {
		Code, Name    string
		Symbol        *string
		ReferenceRate *rate
	}
	var web []currencyhandler.CurrencyResponse
	f.call(t, http.MethodGet, "/api/currencies", "", nil, http.StatusOK, &web)
	session := connectFinancialMCP(t, f, f.otherID)
	result := callFinancialMCP[struct{ Currencies []currency }](t, session, currenciesTool, nil)
	require.Len(t, result.Currencies, len(web))
	currencies := make(map[string]*rate, len(web))
	for i, c := range result.Currencies {
		require.Equal(t, web[i].Code, c.Code)
		require.Equal(t, web[i].Name, c.Name)
		require.Equal(t, web[i].Symbol, c.Symbol)
		currencies[c.Code] = c.ReferenceRate
	}
	require.Contains(t, currencies, "RUB")
	require.Nil(t, currencies["RUB"])
	eur := currencies["EUR"]
	require.NotNil(t, eur)
	require.NotNil(t, eur.FetchedAt)
	require.WithinDuration(t, fetched, *eur.FetchedAt, 0)
	require.Equal(t, &rate{"reference", "USD", "EUR", .8, eur.FetchedAt}, eur)
	require.Equal(t, &rate{"reference", "USD", "USD", 1, nil}, currencies["USD"])
	require.NotContains(t, currencies, "GBP")
	require.NotContains(t, currencies, "XXX")
}
