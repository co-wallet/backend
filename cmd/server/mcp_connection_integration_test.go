package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/co-wallet/backend/internal/middleware"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/repository"
	"github.com/co-wallet/backend/internal/service"
)

func newMCPTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("BALANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("BALANCE_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(admin.Close)
	schema := pgx.Identifier{"mcp_test_" + uuid.NewString()}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := admin.Exec(context.WithoutCancel(ctx), "DROP SCHEMA "+schema+" CASCADE")
		require.NoError(t, err)
	})
	cfg, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	sqlDB := stdlib.OpenDB(*cfg.ConnConfig)
	defer func() { require.NoError(t, sqlDB.Close()) }()
	require.NoError(t, goose.SetDialect("postgres"))
	require.NoError(t, goose.Up(sqlDB, "../../migrations"))
	return pool
}

func seedMCPTestUsers(t *testing.T, pool *pgxpool.Pool) (ownerID, otherID string) {
	t.Helper()
	ownerID, otherID = uuid.NewString(), uuid.NewString()
	_, err := pool.Exec(t.Context(), `INSERT INTO users(id, username, email, password_hash, is_admin)
		VALUES ($1, 'owner', 'owner@test', 'unused', true), ($2, 'other', 'other@test', 'unused', false)`, ownerID, otherID)
	require.NoError(t, err)
	return ownerID, otherID
}

func TestMCPConnectionLifecycle(t *testing.T) {
	pool := newMCPTestPool(t)
	ctx := t.Context()
	ownerID, otherID := seedMCPTestUsers(t, pool)

	users := repository.NewUserRepository(pool)
	auth := service.NewAuthService(users, "test-signing-key")
	connections := service.NewMCPConnectionService(repository.NewMCPConnectionRepository(pool))
	owner, err := auth.IssueTokens(model.User{ID: ownerID, IsAdmin: true})
	require.NoError(t, err)
	other, err := auth.IssueTokens(model.User{ID: otherID})
	require.NoError(t, err)

	var logs bytes.Buffer
	originalLogger := chimw.DefaultLogger
	chimw.DefaultLogger = chimw.RequestLogger(&chimw.DefaultLogFormatter{Logger: log.New(&logs, "", 0), NoColor: true})
	defer func() { chimw.DefaultLogger = originalLogger }()

	router := newRouter(auth, service.NewUserService(users), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, connections, nil, nil)
	mux := http.NewServeMux()
	mux.Handle("/", router)
	// The protected transport fixture reuses a session ID across calls.
	mux.Handle("/mcp-test", chimw.Logger(middleware.MCPAuth(connections)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, false, r.Context().Value(middleware.ContextIsAdmin))
		_, err := io.WriteString(w, middleware.UserIDFromCtx(r.Context()))
		require.NoError(t, err)
	}))))
	call := func(method, path, token, body string, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Mcp-Session-Id", "same-session")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		require.Equal(t, wantStatus, w.Code, w.Body.String())
		return w
	}

	const path = "/api/users/me/mcp-connections"
	call(http.MethodPost, path, owner.AccessToken, `{"name":"Assistant"}`, http.StatusBadRequest)
	call(http.MethodPost, path, owner.AccessToken, `{"name":"Assistant","scope":"write"}`, http.StatusBadRequest)
	body, err := json.Marshal(map[string]string{"name": "Assistant", "scope": "read", "userId": otherID})
	require.NoError(t, err)
	call(http.MethodPost, path, owner.AccessToken, string(body), http.StatusBadRequest)
	call(http.MethodGet, "/api/users/"+otherID+"/mcp-connections", owner.AccessToken, "", http.StatusNotFound)

	type connectionJSON struct {
		ID        string  `json:"id"`
		Name      string  `json:"name"`
		Scope     string  `json:"scope"`
		Token     string  `json:"token"`
		RevokedAt *string `json:"revokedAt"`
	}
	issue := func(session string) connectionJSON {
		t.Helper()
		w := call(http.MethodPost, path, session, `{"name":"Ассистент","scope":"read"}`, http.StatusCreated)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		var created connectionJSON
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
		require.NotEmpty(t, created.ID)
		require.NotEmpty(t, created.Token)
		require.Equal(t, "Ассистент", created.Name)
		require.Equal(t, "read", created.Scope)
		require.Nil(t, created.RevokedAt)
		return created
	}
	created := issue(owner.AccessToken)
	another := issue(owner.AccessToken)
	foreign := issue(other.AccessToken)
	require.NotEqual(t, created.Token, another.Token)

	var storedHash []byte
	require.NoError(t, pool.QueryRow(ctx, `SELECT token_hash FROM mcp_connections WHERE id = $1`, created.ID).Scan(&storedHash))
	hash := sha256.Sum256([]byte(created.Token))
	require.Equal(t, hash[:], storedHash)

	list := func(session string, ids ...string) map[string]connectionJSON {
		t.Helper()
		w := call(http.MethodGet, path, session, "", http.StatusOK)
		require.NotContains(t, w.Body.String(), "token")
		var items []connectionJSON
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &items))
		byID := make(map[string]connectionJSON, len(items))
		for _, item := range items {
			byID[item.ID] = item
		}
		require.Len(t, byID, len(ids))
		for _, id := range ids {
			require.Contains(t, byID, id)
		}
		return byID
	}
	list(owner.AccessToken, created.ID, another.ID)
	list(other.AccessToken, foreign.ID)
	call(http.MethodDelete, path+"/"+foreign.ID, owner.AccessToken, "", http.StatusNotFound)
	call(http.MethodDelete, path+"/"+created.ID, other.AccessToken, "", http.StatusNotFound)
	call(http.MethodGet, path, created.Token, "", http.StatusUnauthorized)
	call(http.MethodPost, "/mcp-test", owner.AccessToken, "", http.StatusUnauthorized)
	call(http.MethodPost, "/mcp-test", "", "", http.StatusUnauthorized)
	call(http.MethodPost, "/mcp-test", "malformed", "", http.StatusUnauthorized)
	unknown := created.Token[:len(created.Token)-1] + "?"
	call(http.MethodPost, "/mcp-test", unknown, "", http.StatusUnauthorized)
	w := call(http.MethodPost, "/mcp-test", created.Token, "", http.StatusOK)
	require.Equal(t, ownerID, w.Body.String())
	w = call(http.MethodPost, "/mcp-test", foreign.Token, "", http.StatusOK)
	require.Equal(t, otherID, w.Body.String())

	call(http.MethodDelete, path+"/"+created.ID, owner.AccessToken, "", http.StatusNoContent)
	w = call(http.MethodPost, "/mcp-test", created.Token, "", http.StatusUnauthorized)
	require.Equal(t, `Bearer error="invalid_token"`, w.Header().Get("WWW-Authenticate"))
	revokedAt := list(owner.AccessToken, created.ID, another.ID)[created.ID].RevokedAt
	require.NotNil(t, revokedAt)
	call(http.MethodDelete, path+"/"+created.ID, owner.AccessToken, "", http.StatusNoContent)
	require.Equal(t, revokedAt, list(owner.AccessToken, created.ID, another.ID)[created.ID].RevokedAt)
	call(http.MethodGet, "/api/users/me", owner.AccessToken, "", http.StatusOK)
	call(http.MethodPost, "/mcp-test", another.Token, "", http.StatusOK)
	call(http.MethodPost, "/mcp-test", foreign.Token, "", http.StatusOK)

	_, err = pool.Exec(ctx, "UPDATE users SET is_active = false WHERE id = $1", otherID)
	require.NoError(t, err)
	call(http.MethodPost, "/mcp-test", foreign.Token, "", http.StatusUnauthorized)
	call(http.MethodPost, path, other.AccessToken, `{"name":"Assistant","scope":"read"}`, http.StatusUnauthorized)

	require.NotEmpty(t, logs.String())
	for _, token := range []string{created.Token, another.Token, foreign.Token} {
		require.NotContains(t, logs.String(), token)
	}
}
