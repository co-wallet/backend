package mcphandler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/middleware"
	"github.com/co-wallet/backend/internal/model"
)

type accountReader interface {
	ListAvailableTransferAccounts(ctx context.Context, userID string) ([]model.TransferAccount, error)
	ListByUser(ctx context.Context, userID string) ([]model.Account, error)
	ListWithBalances(ctx context.Context, userID, currency string) ([]model.AccountWithBalance, error)
	GetMembers(ctx context.Context, userID, accountID string) ([]model.AccountMember, error)
}

type categoryLister interface {
	List(ctx context.Context, userID string, kind model.CategoryType) ([]model.Category, error)
}

type analyticsReader interface {
	Summary(ctx context.Context, userID string, filter model.AnalyticsPeriodFilter) (model.CategorizedAnalytics, error)
	IncomeSummary(ctx context.Context, userID string, filter model.AnalyticsPeriodFilter) (model.IncomeSummary, error)
	TagBreakdown(ctx context.Context, userID string, filter model.AnalyticsPeriodFilter, kind model.TransactionType) (model.TagBreakdown, error)
	CashFlow(ctx context.Context, userID string, filter model.AnalyticsPeriodFilter, interval model.AnalyticsInterval) (model.CashFlow, error)
	TotalBalance(ctx context.Context, userID string, filter model.TotalBalanceFilter) (model.TotalBalance, error)
}

type costReader interface {
	Calculate(ctx context.Context, userID string, filter model.ExpenseCostFilter) (model.ExpenseCostReport, error)
}

type draftPreparer interface {
	PrepareExpenseCostForDraft(context.Context, string, string, int64, []string, model.ExpenseCostFilter) (model.DraftPackage, error)
	PrepareExpenseCost(ctx context.Context, userID string, filter model.ExpenseCostFilter) (model.DraftPackage, error)
	PrepareTransactionEdit(ctx context.Context, userID, id string, edit model.TransactionEdit) (model.DraftPackage, error)
}

type draftService interface {
	transactionBatchWriter
	transactionBatchEditor
	draftPreparer
	bankDraftWriter
	draftReader
}

type Services struct {
	Accounts   accountReader
	Categories categoryLister
	Tags       tagLister
	Currencies currencyLister
	Analytics  analyticsReader
	Costs      costReader
	Drafts     draftService
	History    transactionReader
}

func New(services Services, appURL string) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "co-wallet", Version: "1.0.0"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
	})
	links := draftLinks(strings.TrimRight(appURL, "/"))
	registerAccountTools(server, services.Accounts)
	registerTransferAccountTool(server, services.Accounts)
	registerCategoryTools(server, services.Categories)
	registerTagsTool(server, services.Tags)
	registerCurrenciesTool(server, services.Currencies)
	registerSummaryTool(server, services.Analytics)
	registerAnalyticsTools(server, services.Analytics)
	registerTransactionTools(server, services.History)
	registerTransactionEditTool(server, services.Drafts, links)
	registerTransactionBatchTool(server, services.Drafts, links)
	registerTransactionBatchEditTool(server, services.Drafts, links)
	registerExpenseCostTools(server, services.Costs, services.Drafts, links)
	registerBankImportTools(server, services.Drafts, links)
	registerDraftTools(server, services.Drafts, links)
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

func registerTool[In, Out any](server *mcp.Server, tool *mcp.Tool, run func(context.Context, string, In) (Out, error)) {
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, input In) (*mcp.CallToolResult, Out, error) {
		userID := middleware.UserIDFromCtx(ctx)
		if userID == "" {
			var empty Out
			return nil, empty, errors.New("MCP connection is required")
		}
		result, err := run(ctx, userID, input)
		if err != nil {
			return nil, result, toolError(ctx, tool.Name, err)
		}
		return nil, result, nil
	})
}

func toolError(ctx context.Context, name string, err error) error {
	switch {
	case errors.Is(err, apperr.ErrValidation):
		return fmt.Errorf("invalid tool arguments: %w", err)
	case errors.Is(err, apperr.ErrNotFound), errors.Is(err, apperr.ErrForbidden):
		return errors.New("the requested data or draft is unavailable")
	case errors.Is(err, apperr.ErrConflict):
		return errors.New("the draft or its underlying data changed. Refresh it before trying again")
	default:
		slog.ErrorContext(ctx, "MCP tool failed", "tool", name, "err", err)
		return errors.New("the requested operation could not be completed")
	}
}

func parseToolUUID(field, raw string) (string, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%s must contain valid UUIDs: %w", field, apperr.ErrValidation)
	}
	return id.String(), nil
}

type draftLink struct {
	PackageID string `json:"packageId"`
	ReviewURL string `json:"reviewUrl"`
	Version   int64  `json:"version"`
}

type draftLinks string

func (base draftLinks) to(draft model.DraftPackageSummary) draftLink {
	return draftLink{PackageID: draft.ID, Version: draft.Version, ReviewURL: string(base) + "/transaction-draft-packages/" + draft.ID}
}
