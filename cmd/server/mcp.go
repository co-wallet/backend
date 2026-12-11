package main

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	mcphandler "github.com/co-wallet/backend/internal/handler/mcp"
	"github.com/co-wallet/backend/internal/repository"
	"github.com/co-wallet/backend/internal/service"
)

func newWalletMCP(pool *pgxpool.Pool, appURL string, accounts *service.AccountService, categories *service.CategoryService, drafts *service.TransactionDraftService, transactions *service.TransactionService, tags *service.TagService, currencies *service.CurrencyService) http.Handler {
	return mcphandler.New(mcphandler.Services{
		Accounts: accounts, Categories: categories, Drafts: drafts, History: transactions,
		Tags: tags, Currencies: currencies,
		Analytics: service.NewMCPAnalyticsService(repository.NewAnalyticsRepository(pool),
			repository.NewAccountRepository(pool), repository.NewUserRepository(pool)),
		Costs: service.NewExpenseCostService(repository.NewTransactionRepository(pool)).WithVisibleEvidence(),
	}, appURL)
}
