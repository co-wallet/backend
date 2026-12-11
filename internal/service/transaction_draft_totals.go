package service

import (
	"cmp"
	"slices"

	"github.com/co-wallet/backend/internal/model"
)

func summarizeAppliedDraft(proposals []model.DraftProposal) []model.DraftAppliedTotal {
	type group struct{ currency, kind string }
	totals := make(map[group]importAmount)
	add := func(currency, kind string, amount float64) {
		key := group{currency, kind}
		total := totals[key]
		total.add(draftMoneyUnits(amount))
		totals[key] = total
	}
	for _, proposal := range proposals {
		if proposal.Status != model.DraftApplied || proposal.After == nil {
			continue
		}
		tx := proposal.After
		add(tx.Currency, string(tx.Type), tx.Amount)
		if tx.AccountTo != nil {
			add(tx.AccountTo.Currency, "transfer_credit", draftTransferCreditAmount(tx))
		}
	}
	result := make([]model.DraftAppliedTotal, 0, len(totals))
	for key, total := range totals {
		amount := total.result()
		result = append(result, model.DraftAppliedTotal{Currency: key.currency, Type: key.kind, Count: amount.Count, Amount: amount.Amount})
	}
	slices.SortFunc(result, func(a, b model.DraftAppliedTotal) int {
		return cmp.Or(cmp.Compare(a.Currency, b.Currency), cmp.Compare(a.Type, b.Type))
	})
	return result
}

func draftTransferCreditAmount(tx *model.Transaction) float64 {
	if tx.ToAmount != nil {
		return *tx.ToAmount
	}
	return tx.Amount
}
