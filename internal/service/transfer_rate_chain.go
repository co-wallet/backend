package service

import "github.com/co-wallet/backend/internal/model"

func finishTransferRateChain(result *model.TransferRateResult) {
	ordered := orderTransferRateStages(result.Stages)
	if ordered == nil {
		ids := make([]string, len(result.Stages))
		for i, stage := range result.Stages {
			ids[i] = stage.TransferID
		}
		result.Issues = append(result.Issues, model.TransferRateIssue{Code: model.TransferRateAmbiguousChain, TransferIDs: ids})
		return
	}
	result.Stages = ordered
	first, last := ordered[0], ordered[len(ordered)-1]
	result.Debited, result.Credited = first.DebitWithFees, last.CreditAfterFees
	valid := first.Rate != nil
	for i := 1; i < len(ordered); i++ {
		prev, stage := ordered[i-1], ordered[i]
		valid = valid && stage.Rate != nil
		ids := []string{prev.TransferID, stage.TransferID}
		if prev.Date.After(stage.Date) {
			valid = false
			result.Issues = append(result.Issues, model.TransferRateIssue{Code: model.TransferRateDifferentDates, TransferIDs: ids})
		}
		if prev.ToCurrency != stage.FromCurrency || (prev.CreditAfterFees != nil && stage.DebitWithFees != nil &&
			transferMoneyUnits(*prev.CreditAfterFees) != transferMoneyUnits(*stage.DebitWithFees)) {
			valid = false
			result.Issues = append(result.Issues, model.TransferRateIssue{Code: model.TransferRateUnmatchedAmounts, TransferIDs: ids})
		}
	}
	if valid {
		result.Rate = &model.DirectedTransferRate{
			FromCurrency: first.FromCurrency, ToCurrency: last.ToCurrency,
			ToPerFrom: float64(transferMoneyUnits(*result.Credited)) / float64(transferMoneyUnits(*result.Debited)),
		}
	}
}

// Each intermediate account must have one incoming and one outgoing transfer.
// The whole selection must be traversable from a single source without cycles.
func orderTransferRateStages(stages []model.TransferRateStage) []model.TransferRateStage {
	if len(stages) == 1 {
		return stages
	}
	outgoing := make(map[string]model.TransferRateStage, len(stages))
	incoming := make(map[string]bool, len(stages))
	for _, stage := range stages {
		if _, branches := outgoing[stage.FromAccountID]; branches || incoming[stage.ToAccountID] || stage.ToAccountID == "" {
			return nil
		}
		outgoing[stage.FromAccountID] = stage
		incoming[stage.ToAccountID] = true
	}
	var firstAccount string
	for _, stage := range stages {
		if !incoming[stage.FromAccountID] {
			if firstAccount != "" {
				return nil
			}
			firstAccount = stage.FromAccountID
		}
	}
	ordered := make([]model.TransferRateStage, 0, len(stages))
	for account := firstAccount; account != ""; {
		stage, exists := outgoing[account]
		if !exists {
			break
		}
		ordered = append(ordered, stage)
		delete(outgoing, account)
		account = stage.ToAccountID
	}
	if len(ordered) != len(stages) {
		return nil
	}
	return ordered
}
