package accounthandler

import (
	"time"

	"github.com/co-wallet/backend/internal/model"
)

type BalanceResponse struct {
	Native          float64 `json:"native" jsonschema:"The connected user's share in the account currency."`
	Display         float64 `json:"display" jsonschema:"The connected user's share in the display currency."`
	TotalNative     float64 `json:"totalNative" jsonschema:"The whole account balance in the account currency."`
	TotalDisplay    float64 `json:"totalDisplay" jsonschema:"The whole account balance in the display currency."`
	DisplayCurrency string  `json:"displayCurrency" jsonschema:"The currency used for display and totalDisplay."`
}

func NewBalanceResponse(b model.AccountBalance, currency string) BalanceResponse {
	return BalanceResponse{
		Native:          b.BalanceNative,
		Display:         b.BalanceDisplay,
		TotalNative:     b.TotalNative,
		TotalDisplay:    b.TotalDisplay,
		DisplayCurrency: currency,
	}
}

type AccountResponse struct {
	AcceptTransfers    bool             `json:"acceptTransfers"`
	ID                 string           `json:"id"`
	OwnerID            string           `json:"ownerId"`
	Name               string           `json:"name"`
	AccessMode         string           `json:"accessMode"`
	Kind               string           `json:"kind"`
	Currency           string           `json:"currency"`
	Icon               *string          `json:"icon"`
	InitialBalance     float64          `json:"initialBalance"`
	InitialBalanceDate time.Time        `json:"initialBalanceDate"`
	Members            []MemberResponse `json:"members,omitempty"`
	Balance            *BalanceResponse `json:"balance,omitempty"`
}

type MemberResponse struct {
	AccountID    string  `json:"accountId"`
	UserID       string  `json:"userId"`
	Username     string  `json:"username"`
	DefaultShare float64 `json:"defaultShare"`
}

func toAccountResponse(a model.Account) AccountResponse {
	return AccountResponse{
		ID:                 a.ID,
		AcceptTransfers:    a.AcceptTransfers,
		OwnerID:            a.OwnerID,
		Name:               a.Name,
		AccessMode:         string(a.AccessMode),
		Kind:               string(a.Kind),
		Currency:           a.Currency,
		Icon:               a.Icon,
		InitialBalance:     a.InitialBalance,
		InitialBalanceDate: a.InitialBalanceDate,
	}
}

func toAccountResponseWithMembers(a model.Account, members []model.AccountMember) AccountResponse {
	resp := toAccountResponse(a)
	resp.Members = toMemberResponses(members)
	return resp
}

func toMemberResponse(m model.AccountMember) MemberResponse {
	return MemberResponse{
		AccountID:    m.AccountID,
		UserID:       m.UserID,
		Username:     m.Username,
		DefaultShare: m.DefaultShare,
	}
}

func toMemberResponses(members []model.AccountMember) []MemberResponse {
	out := make([]MemberResponse, len(members))
	for i, m := range members {
		out[i] = toMemberResponse(m)
	}
	return out
}

type TransferAccountResponse struct {
	OwnerUsername string  `json:"ownerUsername,omitempty"`
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Icon          *string `json:"icon"`
	Currency      string  `json:"currency"`
}
