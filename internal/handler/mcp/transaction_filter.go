package mcphandler

import (
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

type transactionHistoryFilter struct {
	DateFrom    string                  `json:"dateFrom,omitempty" jsonschema:"Inclusive first date in YYYY-MM-DD."`
	DateTo      string                  `json:"dateTo,omitempty" jsonschema:"Inclusive last date in YYYY-MM-DD."`
	AccountIDs  []string                `json:"accountIds,omitempty" jsonschema:"Account IDs to match. A transfer matches either side."`
	Types       []model.TransactionType `json:"types,omitempty" jsonschema:"Transaction types to include: expense, income, transfer."`
	CategoryIDs []string                `json:"categoryIds,omitempty" jsonschema:"Category IDs from list_categories. Matches any supplied category."`
	TagIDs      []string                `json:"tagIds,omitempty" jsonschema:"Tag IDs from a transaction's tags."`
	TagMode     string                  `json:"tagMode,omitempty" jsonschema:"or to match any tag (default), and to match all tags."`
	Search      string                  `json:"search,omitempty" jsonschema:"Case-insensitive literal substring of the description."`
	Page        *int                    `json:"page,omitempty" jsonschema:"One-based page number. Defaults to 1."`
	Limit       *int                    `json:"limit,omitempty" jsonschema:"Page size from 1 to 100. Defaults to 50."`
}

func (in transactionHistoryFilter) toModel() (model.TransactionFilter, error) {
	page, limit, err := in.pagination()
	if err != nil {
		return model.TransactionFilter{}, err
	}
	from, to, err := in.dates()
	if err != nil {
		return model.TransactionFilter{}, err
	}
	for _, kind := range in.Types {
		if !kind.IsValid() {
			return model.TransactionFilter{}, fmt.Errorf("types must contain expense, income or transfer: %w", apperr.ErrValidation)
		}
	}
	switch in.TagMode {
	case "", "or", "and":
	default:
		return model.TransactionFilter{}, fmt.Errorf("tagMode must be %q or %q: %w", "or", "and", apperr.ErrValidation)
	}
	filter := model.TransactionFilter{
		Page: page, Limit: limit, DateFrom: from, DateTo: to, Types: in.Types,
		TagMode: in.TagMode, Search: in.Search,
	}
	if err := in.parseIDs(&filter); err != nil {
		return model.TransactionFilter{}, err
	}
	return filter, nil
}

func (in transactionHistoryFilter) parseIDs(filter *model.TransactionFilter) error {
	for _, item := range []struct {
		name string
		raw  []string
		ids  *[]string
	}{
		{"accountIds", in.AccountIDs, &filter.AccountIDs},
		{"categoryIds", in.CategoryIDs, &filter.CategoryIDs},
		{"tagIds", in.TagIDs, &filter.TagIDs},
	} {
		for _, raw := range item.raw {
			id, err := parseTransactionHistoryID(item.name, raw)
			if err != nil {
				return err
			}
			*item.ids = append(*item.ids, id)
		}
	}
	return nil
}

func parseTransactionHistoryID(field, raw string) (string, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%s must contain valid UUIDs: %w", field, apperr.ErrValidation)
	}
	return id.String(), nil
}

func (in transactionHistoryFilter) pagination() (int, int, error) {
	page, limit := 1, 50
	if in.Page != nil {
		page = *in.Page
	}
	if in.Limit != nil {
		limit = *in.Limit
	}
	if limit < 1 || limit > 100 {
		return 0, 0, fmt.Errorf("limit must be between 1 and 100: %w", apperr.ErrValidation)
	}
	// MCP clients represent numbers as JSON doubles. Keep the page exact
	// and the repository's integer offset within the platform range.
	maxPage := min(1<<53-1, int64(math.MaxInt/limit))
	if page < 1 || int64(page) > maxPage {
		return 0, 0, fmt.Errorf("page is outside the supported range: %w", apperr.ErrValidation)
	}
	return page, limit, nil
}

func (in transactionHistoryFilter) dates() (*time.Time, *time.Time, error) {
	from, err := parseTransactionHistoryDate("dateFrom", in.DateFrom)
	if err != nil {
		return nil, nil, err
	}
	to, err := parseTransactionHistoryDate("dateTo", in.DateTo)
	if err != nil {
		return nil, nil, err
	}
	if from != nil && to != nil && to.Before(*from) {
		return nil, nil, fmt.Errorf("dateFrom must be on or before dateTo: %w", apperr.ErrValidation)
	}
	return from, to, nil
}

func parseTransactionHistoryDate(field, raw string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	date, err := time.Parse(time.DateOnly, raw)
	if err != nil {
		return nil, fmt.Errorf("%s must use YYYY-MM-DD format: %w", field, apperr.ErrValidation)
	}
	return &date, nil
}
