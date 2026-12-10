package mcphandler

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/model"
)

type accountLister interface {
	ListByUser(ctx context.Context, userID string) ([]model.Account, error)
}

func New(accounts accountLister) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "co-wallet", Version: "1.0.0"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
	})
	registerAccountTools(server, accounts)
	transport := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 true,
		PropagateRequestCancellation: true,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Отдельные MCP-клиенты не отправляют Origin. За прокси исходная схема
		// запроса может отличаться от схемы подключения к backend.
		for _, origin := range r.Header.Values("Origin") {
			if origin != "https://"+r.Host && origin != "http://"+r.Host {
				http.Error(w, "invalid origin", http.StatusForbidden)
				return
			}
		}
		transport.ServeHTTP(w, r)
	})
}
