package mcphandler

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/model"
)

type currencyLister interface {
	ListActive(ctx context.Context, extraCodes []string) ([]model.CurrencyWithRate, error)
}

type referenceRate struct {
	Kind          string     `json:"kind" jsonschema:"Reference exchange rate from the currency catalog."`
	BaseCurrency  string     `json:"baseCurrency"`
	QuoteCurrency string     `json:"quoteCurrency"`
	Rate          float64    `json:"rate" jsonschema:"Units of the quote currency per one unit of the base currency."`
	FetchedAt     *time.Time `json:"fetchedAt,omitempty" jsonschema:"Time when the rate was fetched, when available."`
}

type currency struct {
	Code          string         `json:"code"`
	Name          string         `json:"name"`
	Symbol        *string        `json:"symbol,omitempty"`
	ReferenceRate *referenceRate `json:"referenceRate,omitempty" jsonschema:"Reference rate from USD, when available."`
}

type currencyList struct {
	Currencies []currency `json:"currencies"`
}

func registerCurrenciesTool(server *mcp.Server, currencies currencyLister) {
	registerTool(server, &mcp.Tool{
		Name:        "list_currencies",
		Description: "List supported co-wallet currencies and their available reference exchange rates from USD.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ string, _ struct{}) (currencyList, error) {
		items, err := currencies.ListActive(ctx, nil)
		if err != nil {
			return currencyList{}, err
		}
		out := currencyList{Currencies: make([]currency, len(items))}
		for i, item := range items {
			c := currency{Code: item.Code, Name: item.Name, Symbol: item.Symbol}
			if item.RateToUSD > 0 {
				c.ReferenceRate = &referenceRate{
					Kind: "reference", BaseCurrency: "USD", QuoteCurrency: item.Code,
					Rate: item.RateToUSD, FetchedAt: item.RateFetchedAt,
				}
			}
			out.Currencies[i] = c
		}
		return out, nil
	})
}
