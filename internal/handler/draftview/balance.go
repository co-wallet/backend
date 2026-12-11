package draftview

import "github.com/co-wallet/backend/internal/model"

type Balance struct {
	AccountID   string `json:"accountId"`
	AccountName string `json:"accountName"`
	Currency    string `json:"currency"`
	Current     string `json:"current"`
	Change      string `json:"change"`
	Projected   string `json:"projected"`
}

func Balances(rows []model.DraftBalanceProjection) []Balance {
	result := make([]Balance, len(rows))
	for i, row := range rows {
		result[i] = Balance(row)
	}
	return result
}
