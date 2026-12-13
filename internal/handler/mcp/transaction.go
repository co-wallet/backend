package mcphandler

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/model"
	"github.com/co-wallet/backend/internal/ptr"
)

type transactionReader interface {
	List(ctx context.Context, userID string, filter model.TransactionFilter) ([]model.Transaction, error)
	GetByID(ctx context.Context, userID, id string) (model.Transaction, error)
}

type transactionLookup struct {
	ID string `json:"transactionId" jsonschema:"Saved transaction ID from list_transactions."`
}

type transactionPage struct {
	Transactions []historyTransaction `json:"transactions"`
	Page         int                  `json:"page"`
	Limit        int                  `json:"limit"`
}

type historyTag struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type historyTransaction struct {
	Revision               int64                 `json:"revision" jsonschema:"Saved transaction revision for expectedRevision; zero for a planned creation."`
	ID                     string                `json:"id"`
	Type                   model.TransactionType `json:"type"`
	Date                   time.Time             `json:"date"`
	Description            *string               `json:"description,omitempty"`
	AccountID              string                `json:"accountId"`
	AccountName            string                `json:"accountName"`
	AccountOwnerUsername   string                `json:"accountOwnerUsername"`
	Amount                 *float64              `json:"amount,omitempty" jsonschema:"Amount in the source currency."`
	Currency               string                `json:"currency,omitempty"`
	ToAccountID            *string               `json:"toAccountId,omitempty"`
	ToAccountName          string                `json:"toAccountName,omitempty"`
	ToAccountOwnerUsername string                `json:"toAccountOwnerUsername,omitempty"`
	ToAmount               *float64              `json:"toAmount,omitempty" jsonschema:"Amount credited in toCurrency."`
	ToCurrency             string                `json:"toCurrency,omitempty"`
	CategoryID             *string               `json:"categoryId,omitempty"`
	CategoryName           *string               `json:"categoryName,omitempty"`
	Tags                   []historyTag          `json:"tags"`
	UserShareAmount        *float64              `json:"userShareAmount,omitempty" jsonschema:"The connected user's saved share in the source currency, when available."`
	DefaultCurrency        *string               `json:"defaultCurrency,omitempty"`
	DefaultCurrencyAmount  *float64              `json:"defaultCurrencyAmount,omitempty" jsonschema:"The stored total for the transaction in defaultCurrency, when available."`
	ReadOnly               bool                  `json:"readOnly" jsonschema:"True when source-only metadata is hidden. Both sides may edit common transfer fields and propose deletion."`
}

func registerTransactionTools(server *mcp.Server, transactions transactionReader) {
	registerTool(server, &mcp.Tool{
		Name: "list_transactions", Description: "Find saved expenses, incomes and transfers visible to the connected user. Returns one page ordered newest first. Use the IDs to get transaction details.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, input transactionHistoryFilter) (transactionPage, error) {
		filter, err := input.toModel()
		if err != nil {
			return transactionPage{}, err
		}
		items, err := transactions.List(ctx, userID, filter)
		if err != nil {
			return transactionPage{}, err
		}
		out := transactionPage{Transactions: make([]historyTransaction, len(items)), Page: filter.Page, Limit: filter.Limit}
		for i, item := range items {
			out.Transactions[i] = toHistoryTransaction(item, userID)
		}
		return out, nil
	})
	registerTool(server, &mcp.Tool{
		Name: "get_transaction", Description: "Get a saved transaction by ID with its accounts, amounts, category, tags and the connected user's saved share when visible.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, input transactionLookup) (historyTransaction, error) {
		id, err := parseToolUUID("transactionId", input.ID)
		if err != nil {
			return historyTransaction{}, err
		}
		item, err := transactions.GetByID(ctx, userID, id)
		if err != nil {
			return historyTransaction{}, err
		}
		return toHistoryTransaction(item, userID), nil
	})
}

func toHistoryTransaction(tx model.Transaction, userID string) historyTransaction {
	out := historyTransaction{
		Revision: tx.Revision, ID: tx.ID, Type: tx.Type, Date: tx.Date, Description: tx.Description, ReadOnly: tx.ReadOnly,
		AccountID: tx.AccountID, AccountName: tx.Account.Name, AccountOwnerUsername: tx.Account.OwnerUsername,
		CategoryID: tx.CategoryID, CategoryName: tx.CategoryName,
		DefaultCurrency: tx.DefaultCurrency, DefaultCurrencyAmount: tx.DefaultCurrencyAmount,
		Tags: make([]historyTag, len(tx.Tags)),
	}
	if tx.AccountTo != nil {
		out.ToAccountID, out.ToAccountName = tx.ToAccountID, tx.AccountTo.Name
		out.ToAccountOwnerUsername, out.ToCurrency = tx.AccountTo.OwnerUsername, tx.AccountTo.Currency
		out.ToAmount = tx.ToAmount
		if out.ToAmount == nil {
			out.ToAmount = ptr.To(tx.Amount)
		}
	}
	out.Amount, out.Currency = ptr.To(tx.Amount), tx.Currency
	for i, tag := range tx.Tags {
		out.Tags[i] = historyTag{ID: tag.ID, Name: tag.Name}
	}
	for _, share := range tx.Shares {
		if share.UserID == userID {
			out.UserShareAmount = ptr.To(share.Amount)
			break
		}
	}
	return out
}
