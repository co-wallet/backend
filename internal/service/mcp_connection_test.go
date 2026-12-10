package service_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/service"
	"github.com/co-wallet/backend/internal/service/mocks"
)

type MCPConnectionServiceSuite struct {
	suite.Suite
	repo *mocks.MockmcpConnectionRepo
	svc  *service.MCPConnectionService
}

func TestMCPConnectionServiceSuite(t *testing.T) {
	suite.Run(t, new(MCPConnectionServiceSuite))
}

func (s *MCPConnectionServiceSuite) SetupTest() {
	s.repo = mocks.NewMockmcpConnectionRepo(gomock.NewController(s.T()))
	s.svc = service.NewMCPConnectionService(s.repo)
}

func (s *MCPConnectionServiceSuite) TestIssueAndAuthenticateRead() {
	ctx := context.Background()
	connection := model.MCPConnection{UserID: "owner", Name: "Ассистент", Scope: model.MCPScopeRead}
	var storedHash []byte
	s.repo.EXPECT().Create(ctx, connection, gomock.Any()).
		DoAndReturn(func(_ context.Context, c model.MCPConnection, hash []byte) (model.MCPConnection, error) {
			storedHash = hash
			c.ID = "connection"
			return c, nil
		})

	got, token, err := s.svc.Create(ctx, connection.UserID, " Ассистент ", model.MCPScopeRead)
	s.Require().NoError(err)
	s.Equal("connection", got.ID)
	s.NotEmpty(token)
	hash := sha256.Sum256([]byte(token))
	s.Equal(hash[:], storedHash)
	s.repo.EXPECT().ActiveUserByToken(ctx, hash[:], model.MCPScopeRead).Return("owner", nil)
	userID, err := s.svc.AuthenticateRead(ctx, token)
	s.Require().NoError(err)
	s.Equal("owner", userID)

	s.repo.EXPECT().ActiveUserByToken(ctx, hash[:], model.MCPScopeRead).Return("", apperr.ErrUnauthorized)
	userID, err = s.svc.AuthenticateRead(ctx, token)
	s.ErrorIs(err, apperr.ErrUnauthorized)
	s.Empty(userID)
}

func (s *MCPConnectionServiceSuite) TestInvalidInput() {
	for _, test := range []struct {
		name  string
		scope model.MCPScope
	}{
		{name: "Assistant"},
		{name: "Assistant", scope: "write"},
		{name: " ", scope: model.MCPScopeRead},
		{name: "Name\x00", scope: model.MCPScopeRead},
		{name: strings.Repeat("я", 101), scope: model.MCPScopeRead},
	} {
		_, token, err := s.svc.Create(context.Background(), "owner", test.name, test.scope)
		s.ErrorIs(err, apperr.ErrValidation)
		s.Empty(token)
	}
	_, err := s.svc.AuthenticateRead(context.Background(), "not-a-token")
	s.ErrorIs(err, apperr.ErrUnauthorized)
	s.ErrorIs(s.svc.Revoke(context.Background(), "owner", "invalid-id"), apperr.ErrNotFound)
}

func (s *MCPConnectionServiceSuite) TestIssueFailureReturnsNoToken() {
	ctx := context.Background()
	dbErr := errors.New("storage unavailable")
	s.repo.EXPECT().Create(ctx, gomock.Any(), gomock.Any()).Return(model.MCPConnection{}, dbErr)
	_, token, err := s.svc.Create(ctx, "owner", "Assistant", model.MCPScopeRead)
	s.ErrorIs(err, dbErr)
	s.Empty(token)
}
