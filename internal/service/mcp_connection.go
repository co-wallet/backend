package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

//go:generate mockgen -source=mcp_connection.go -destination=mocks/mock_mcp_connection_repo.go -package=mocks

const (
	mcpTokenPrefix = "cowallet_mcp_"
	mcpSecretBytes = 32
)

type mcpConnectionRepo interface {
	Create(ctx context.Context, connection model.MCPConnection, tokenHash []byte) (model.MCPConnection, error)
	ListByUser(ctx context.Context, userID string) ([]model.MCPConnection, error)
	Revoke(ctx context.Context, userID, connectionID string) error
	ActiveUserByToken(ctx context.Context, tokenHash []byte, scope model.MCPScope) (string, error)
}

type MCPConnectionService struct {
	repo mcpConnectionRepo
}

func NewMCPConnectionService(repo mcpConnectionRepo) *MCPConnectionService {
	return &MCPConnectionService{repo: repo}
}

func (s *MCPConnectionService) Create(ctx context.Context, userID, name string, scope model.MCPScope) (model.MCPConnection, string, error) {
	if scope != model.MCPScopeRead {
		return model.MCPConnection{}, "", fmt.Errorf("scope must be read: %w", apperr.ErrValidation)
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsFunc(name, unicode.IsControl) {
		return model.MCPConnection{}, "", fmt.Errorf("name must contain 1 to 100 characters without control characters: %w", apperr.ErrValidation)
	}

	var secret [mcpSecretBytes]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return model.MCPConnection{}, "", fmt.Errorf("generate MCP token: %w", err)
	}
	token := mcpTokenPrefix + base64.RawURLEncoding.EncodeToString(secret[:])
	hash := sha256.Sum256([]byte(token))
	connection, err := s.repo.Create(ctx, model.MCPConnection{UserID: userID, Name: name, Scope: scope}, hash[:])
	if err != nil {
		return model.MCPConnection{}, "", fmt.Errorf("create MCP connection: %w", err)
	}
	return connection, token, nil
}

func (s *MCPConnectionService) List(ctx context.Context, userID string) ([]model.MCPConnection, error) {
	return s.repo.ListByUser(ctx, userID)
}

func (s *MCPConnectionService) Revoke(ctx context.Context, userID, connectionID string) error {
	id, err := uuid.Parse(connectionID)
	if err != nil {
		return apperr.ErrNotFound
	}
	return s.repo.Revoke(ctx, userID, id.String())
}

// AuthenticateRead checks the connection in storage for every MCP request.
func (s *MCPConnectionService) AuthenticateRead(ctx context.Context, token string) (string, error) {
	if !strings.HasPrefix(token, mcpTokenPrefix) || len(token) != len(mcpTokenPrefix)+base64.RawURLEncoding.EncodedLen(mcpSecretBytes) {
		return "", apperr.ErrUnauthorized
	}
	hash := sha256.Sum256([]byte(token))
	return s.repo.ActiveUserByToken(ctx, hash[:], model.MCPScopeRead)
}
