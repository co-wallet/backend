package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/repository"
	"github.com/co-wallet/backend/internal/service"
)

func TestMCPServer(t *testing.T) {
	pool := newMCPTestPool(t)
	ownerID, otherID := seedMCPTestUsers(t, pool)
	ctx := t.Context()
	users := repository.NewUserRepository(pool)
	accounts := repository.NewAccountRepository(pool)
	accountSvc := service.NewAccountService(pool, accounts, users)
	auth := service.NewAuthService(users, "test-signing-key")
	connections := service.NewMCPConnectionService(repository.NewMCPConnectionRepository(pool))
	ownerSession, err := auth.IssueTokens(model.User{ID: ownerID, IsAdmin: true})
	require.NoError(t, err)
	otherSession, err := auth.IssueTokens(model.User{ID: otherID})
	require.NoError(t, err)

	txRepo := repository.NewTransactionRepository(pool)
	tags := repository.NewTagRepository(pool)
	mcpHandler := newWalletMCP(pool, "https://wallet.example", accountSvc, service.NewCategoryService(repository.NewCategoryRepository(pool)),
		service.NewTransactionDraftService(pool, txRepo, accounts, tags), service.NewTransactionService(pool, txRepo, accounts, tags),
		service.NewTagService(tags), service.NewCurrencyService(repository.NewCurrencyRepository(pool)))
	server := httptest.NewServer(newRouter(auth, service.NewUserService(users), accountSvc, nil, nil, nil, nil,
		nil, nil, nil, accounts, nil, connections, nil, mcpHandler))
	t.Cleanup(server.Close)
	const path = "/api/mcp"
	const toolName = "list_accounts"
	const connectionPath = "/api/users/me/mcp-connections"

	request := func(method, route, token, origin, protocolVersion, body string, status int) ([]byte, http.Header) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+route, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("MCP-Protocol-Version", protocolVersion)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		response, err := server.Client().Do(req)
		require.NoError(t, err)
		defer func() { require.NoError(t, response.Body.Close()) }()
		payload, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		require.Equal(t, status, response.StatusCode, "%s", payload)
		return payload, response.Header
	}
	type connectionResponse struct{ ID, Token string }
	issue := func(webToken string) connectionResponse {
		t.Helper()
		payload, _ := request(http.MethodPost, connectionPath, webToken, "", "",
			`{"name":"Assistant","scope":"read"}`, http.StatusCreated)
		var connection connectionResponse
		require.NoError(t, json.Unmarshal(payload, &connection))
		require.NotEmpty(t, connection.ID)
		require.NotEmpty(t, connection.Token)
		return connection
	}
	ownerConnection, otherConnection := issue(ownerSession.AccessToken), issue(otherSession.AccessToken)
	ownerToken, otherToken := ownerConnection.Token, otherConnection.Token

	connect := func(token string) *mcp.ClientSession {
		t.Helper()
		client := mcp.NewClient(&mcp.Implementation{Name: "integration-test", Version: "1.0.0"}, nil)
		session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
			Endpoint:   server.URL + path,
			HTTPClient: oauth2.NewClient(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})),
		}, nil)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, session.Close()) })
		require.Equal(t, "co-wallet", session.InitializeResult().ServerInfo.Name)
		require.Equal(t, "2026-07-28", session.InitializeResult().ProtocolVersion)
		return session
	}
	owner := connect(ownerToken)
	other := connect(otherToken)

	tools, err := owner.ListTools(ctx, nil)
	require.NoError(t, err)
	annotations := make(map[string]*mcp.ToolAnnotations)
	for _, tool := range tools.Tools {
		annotations[tool.Name] = tool.Annotations
		require.NotNil(t, tool.InputSchema)
		require.NotNil(t, tool.OutputSchema)
	}
	require.Len(t, annotations, 24)
	for _, name := range []string{toolName, accountBalancesTool, categoriesTool, summaryTool, costTool, listTransactionsTool, getTransactionTool,
		incomeSummaryTool, tagBreakdownTool, cashFlowTool, totalBalanceTool, tagsTool, accountMembersTool, currenciesTool,
		listDraftsTool, getDraftTool, previewDraftTool, transferAccountsTool} {
		require.Contains(t, annotations, name)
		require.True(t, annotations[name].ReadOnlyHint)
	}
	for _, name := range []string{bankImportTool, editBankImportTool, prepareTool, transactionEditTool, "prepare_transaction_batch", "edit_transaction_batch"} {
		require.Contains(t, annotations, name)
		require.False(t, annotations[name].ReadOnlyHint)
		require.True(t, annotations[name].IdempotentHint)
	}
	require.NotNil(t, annotations[bankImportTool].DestructiveHint)
	require.True(t, *annotations[bankImportTool].DestructiveHint)
	require.NotNil(t, annotations[editBankImportTool].DestructiveHint)
	require.True(t, *annotations[editBankImportTool].DestructiveHint)
	require.NotNil(t, annotations[prepareTool].DestructiveHint)
	require.False(t, *annotations[prepareTool].DestructiveHint)
	require.NotNil(t, annotations[transactionEditTool].DestructiveHint)
	require.False(t, *annotations[transactionEditTool].DestructiveHint)

	type accountJSON struct {
		ID         string                  `json:"id"`
		Name       string                  `json:"name"`
		Currency   string                  `json:"currency"`
		AccessMode model.AccountAccessMode `json:"accessMode"`
		Kind       model.AccountKind       `json:"kind"`
	}
	listAccounts := func(session *mcp.ClientSession, want ...model.Account) {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: toolName})
		require.NoError(t, err)
		require.False(t, result.IsError, "%+v", result.Content)
		raw, err := json.Marshal(result.StructuredContent)
		require.NoError(t, err)
		var payload struct {
			Accounts []accountJSON `json:"accounts"`
		}
		require.NoError(t, json.Unmarshal(raw, &payload))
		expected := make([]accountJSON, 0, len(want))
		for _, a := range want {
			expected = append(expected, accountJSON{a.ID, a.Name, a.Currency, a.AccessMode, a.Kind})
		}
		require.NotNil(t, payload.Accounts)
		require.ElementsMatch(t, expected, payload.Accounts)
	}
	createAccount := func(id, name string, mode model.AccountAccessMode, members ...model.CreateAccountMemberReq) model.Account {
		t.Helper()
		account, err := accountSvc.CreateAccount(ctx, id, model.CreateAccountReq{
			Name: name, AccessMode: mode, Kind: model.AccountKindSpending, Currency: "EUR",
			InitialBalanceDate: time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC), Members: members,
		})
		require.NoError(t, err)
		return account
	}
	listAccounts(other)
	ownerOnly := createAccount(ownerID, "Owner funds", model.AccountAccessModePersonal)
	otherOnly := createAccount(otherID, "Other funds", model.AccountAccessModePersonal)
	shared := createAccount(ownerID, "Family funds", model.AccountAccessModeShared,
		model.CreateAccountMemberReq{Username: "owner", DefaultShare: .5},
		model.CreateAccountMemberReq{Username: "other", DefaultShare: .5})
	listAccounts(owner, ownerOnly, shared)
	listAccounts(other, otherOnly, shared)

	spoofed, err := other.CallTool(ctx, &mcp.CallToolParams{Name: toolName, Arguments: map[string]string{"userId": ownerID}})
	require.NoError(t, err)
	require.True(t, spoofed.IsError)
	require.Nil(t, spoofed.StructuredContent)
	_, err = connect(ownerToken).CallTool(ctx, &mcp.CallToolParams{Name: "create_transaction"})
	require.ErrorContains(t, err, `unknown tool "create_transaction"`)

	// Account membership is immutable through the public API. Change the fixture directly.
	require.NoError(t, accounts.RemoveMember(ctx, shared.ID, otherID))
	listAccounts(other, otherOnly)
	listAccounts(owner, ownerOnly, shared)

	const legacyVersion = "2025-11-25"
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"legacy-test","version":"1.0.0"}}}`
	request(http.MethodPost, path, ownerSession.AccessToken, "", "", initialize, http.StatusUnauthorized)
	request(http.MethodPost, path, "invalid-token", "", "", initialize, http.StatusUnauthorized)
	request(http.MethodPost, path, ownerToken, "https://foreign.example", "", initialize, http.StatusForbidden)
	initialized, headers := request(http.MethodPost, path, ownerToken, server.URL, "", initialize, http.StatusOK)
	require.Equal(t, "application/json", headers.Get("Content-Type"))
	require.Empty(t, headers.Get("Mcp-Session-Id"))
	require.Contains(t, string(initialized), `"protocolVersion":"2025-11-25"`)
	request(http.MethodPost, path, ownerToken, "", legacyVersion,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`, http.StatusAccepted)
	legacyResult, _ := request(http.MethodPost, path, ownerToken, "", legacyVersion,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_accounts"}}`, http.StatusOK)
	require.Contains(t, string(legacyResult), shared.ID)
	require.NotContains(t, string(legacyResult), otherOnly.ID)

	request(http.MethodGet, "/api/admin/users", ownerToken, "", "", "", http.StatusUnauthorized)
	request(http.MethodPost, "/api/transactions", ownerToken, "", "", "{}", http.StatusUnauthorized)
	request(http.MethodDelete, connectionPath+"/"+ownerConnection.ID, otherSession.AccessToken,
		"", "", "", http.StatusNotFound)
	listAccounts(owner, ownerOnly, shared)
	request(http.MethodDelete, connectionPath+"/"+ownerConnection.ID, ownerSession.AccessToken,
		"", "", "", http.StatusNoContent)
	_, err = owner.CallTool(ctx, &mcp.CallToolParams{Name: toolName})
	require.ErrorContains(t, err, "Unauthorized")
	request(http.MethodPost, path, ownerToken, "", "", initialize, http.StatusUnauthorized)
	listAccounts(other, otherOnly)
	me, _ := request(http.MethodGet, "/api/users/me", ownerSession.AccessToken, "", "", "", http.StatusOK)
	var profile struct{ ID string }
	require.NoError(t, json.Unmarshal(me, &profile))
	require.Equal(t, ownerID, profile.ID)
}
