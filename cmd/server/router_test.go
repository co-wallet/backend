package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMonefyRequiresAuthentication(t *testing.T) {
	r := newRouter(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	for _, path := range []string{"/api/imports/monefy/availability", "/api/imports/monefy/preview", "/api/imports/monefy/id/options", "/api/imports/monefy/id/confirm"} {
		method := "POST"
		if path == "/api/imports/monefy/availability" {
			method = "GET"
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		require.Equal(t, 401, w.Code)
	}
}

func TestMCPConnectionsRequireWebSession(t *testing.T) {
	r := newRouter(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		path := "/api/users/me/mcp-connections"
		if method == http.MethodDelete {
			path += "/id"
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		require.Equal(t, http.StatusUnauthorized, w.Code)
	}
}

func TestMCPRequiresConnection(t *testing.T) {
	r := newRouter(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, http.NotFoundHandler())
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/api/mcp", nil))
		require.Equal(t, http.StatusUnauthorized, w.Code)
		require.Equal(t, "Bearer", w.Header().Get("WWW-Authenticate"))
	}
}
