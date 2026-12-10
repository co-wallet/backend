package mcpconnection

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/co-wallet/backend/internal/httputil"
	"github.com/co-wallet/backend/internal/middleware"
	"github.com/co-wallet/backend/internal/model"
)

type connectionService interface {
	Create(ctx context.Context, userID, name string, scope model.MCPScope) (model.MCPConnection, string, error)
	List(ctx context.Context, userID string) ([]model.MCPConnection, error)
	Revoke(ctx context.Context, userID, connectionID string) error
}

type Handler struct {
	connections connectionService
}

func New(connections connectionService) *Handler {
	return &Handler{connections: connections}
}

type createRequest struct {
	Name  string         `json:"name"`
	Scope model.MCPScope `json:"scope"`
}

type connectionResponse struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Scope     model.MCPScope `json:"scope"`
	CreatedAt time.Time      `json:"createdAt"`
	RevokedAt *time.Time     `json:"revokedAt"`
}

type createResponse struct {
	connectionResponse
	Token string `json:"token"`
}

func toResponse(c model.MCPConnection) connectionResponse {
	return connectionResponse{
		ID: c.ID, Name: c.Name, Scope: c.Scope, CreatedAt: c.CreatedAt, RevokedAt: c.RevokedAt,
	}
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()

	var req createRequest
	if err := decoder.Decode(&req); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		httputil.JSONError(w, "invalid request body", http.StatusBadRequest)
		return
	}

	connection, token, err := h.connections.Create(r.Context(), middleware.UserIDFromCtx(r.Context()), req.Name, req.Scope)
	if err != nil {
		httputil.HandleServiceError(w, err)
		return
	}
	httputil.JSONResponse(w, createResponse{connectionResponse: toResponse(connection), Token: token}, http.StatusCreated)
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	connections, err := h.connections.List(r.Context(), middleware.UserIDFromCtx(r.Context()))
	if err != nil {
		httputil.HandleServiceError(w, err)
		return
	}
	result := make([]connectionResponse, 0, len(connections))
	for _, c := range connections {
		result = append(result, toResponse(c))
	}
	httputil.JSONResponse(w, result, http.StatusOK)
}

func (h *Handler) Revoke(w http.ResponseWriter, r *http.Request) {
	if err := h.connections.Revoke(r.Context(), middleware.UserIDFromCtx(r.Context()), chi.URLParam(r, "connectionID")); err != nil {
		httputil.HandleServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
