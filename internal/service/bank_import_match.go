package service

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/co-wallet/backend/internal/model"
)

type importMatchData struct {
	accountID, toAccountID, currency, description string
	date                                          time.Time
	kind                                          model.TransactionType
	amount, toAmount                              int64
	identity                                      bankImportIdentity
}

type importMatchCandidate struct {
	importMatchData
	model.BankImportMatch
}

func matchBankImportRows(items []bankImportItem, saved []model.BankImportCandidate) {
	batch := make([]importMatchCandidate, len(items))
	for i, item := range items {
		if item.create != nil {
			batch[i] = importMatchCandidate{item.matchData(), model.BankImportMatch{Position: i + 1}}
		}
	}
	candidates := make([]importMatchCandidate, len(saved))
	for i, candidate := range saved {
		candidates[i] = candidateMatchData(candidate)
	}
	for i := range items {
		item := &items[i]
		item.Status = model.BankImportNeedsClarification
		if item.create != nil {
			item.match(batch, candidates, items)
		}
		switch {
		case item.state.AppliedProposalID != "":
			item.Status = model.BankImportApplied
		case item.state.Decision == model.BankImportExclude:
			item.Status = model.BankImportExcluded
			item.Reasons = append(item.Reasons, "excluded_by_user")
		case item.state.Decision == model.BankImportLegacyReview:
			item.Reasons = append(item.Reasons, "legacy_exclusion_needs_decision")
		}
	}
}

func (i *bankImportItem) match(batch, saved []importMatchCandidate, items []bankImportItem) {
	current := batch[i.Position-1].importMatchData
	var conflicts, exact, possible []model.BankImportMatch
	for _, candidate := range batch {
		if candidate.Position == i.Position || candidate.accountID == "" {
			continue
		}
		other := items[candidate.Position-1]
		if reason := current.compare(candidate.importMatchData); reason == "identity_conflict" {
			conflicts = appendImportMatch(conflicts, candidate, reason)
		} else if reason == "same_bank_operation" || reason == "same_screenshot_row" {
			if (i.duplicateOf == 0 || candidate.Position < i.duplicateOf) && candidate.Position < i.Position {
				i.duplicateOf = candidate.Position
			}
			// A row excluded by the user cannot displace an otherwise eligible row.
			if other.state.AppliedProposalID != "" || (!other.blocked() && candidate.Position < i.Position) {
				exact = appendImportMatch(exact, candidate, reason)
			}
		} else if reason != "" && !other.blocked() && (other.state.AppliedProposalID != "" || candidate.Position < i.Position) {
			possible = appendImportMatch(possible, candidate, reason)
		}
	}
	// Reconciliation covers the entire statement, including applied and
	// excluded rows. Match the submitted source before applying review decisions.
	if i.state.AppliedProposalID != "" || i.blocked() {
		return
	}
	var accounted []model.BankImportMatch
	for _, candidate := range saved {
		switch reason := current.compare(candidate.importMatchData); reason {
		case "identity_conflict":
			conflicts = appendImportMatch(conflicts, candidate, reason)
		case "same_bank_operation", "same_screenshot_row":
			accounted = appendImportMatch(accounted, candidate, reason)
		case "same_details", "same_amount_without_description":
			possible = appendImportMatch(possible, candidate, reason)
		}
	}
	switch {
	case len(conflicts) > 0:
		i.Status, i.Reasons, i.Matches = model.BankImportNeedsClarification, []string{"source_identity_conflict"}, conflicts
	case i.state.Decision == model.BankImportRestore:
		i.Status, i.Matches = model.BankImportSelected, append(append(accounted, exact...), possible...)
	case len(exact) > 0:
		i.Status, i.Reasons, i.Matches = model.BankImportAlreadyAccounted, []string{"repeated_input"}, exact
	case len(accounted) > 0:
		i.Status, i.Reasons, i.Matches = model.BankImportAlreadyAccounted, []string{"exact_duplicate"}, accounted
	case len(possible) > 0:
		i.Status, i.Reasons, i.Matches = model.BankImportPossibleDuplicate, []string{"review_possible_duplicate"}, possible
	default:
		i.Status, i.Matches = model.BankImportSelected, possible
	}
}

func (i bankImportItem) blocked() bool {
	return i.state.Decision == model.BankImportExclude || i.state.Decision == model.BankImportLegacyReview
}

func appendImportMatch(matches []model.BankImportMatch, candidate importMatchCandidate, reason string) []model.BankImportMatch {
	if len(matches) >= 10 {
		return matches
	}
	candidate.Reason = reason
	return append(matches, candidate.BankImportMatch)
}

func (i bankImportItem) matchData() importMatchData {
	data := importMatchData{
		accountID: i.create.AccountID, currency: i.group.Currency, description: i.Description,
		date: i.create.Date, kind: i.group.Type, amount: i.units, identity: i.identity,
	}
	if i.create.ToAccountID != nil {
		data.toAccountID, data.toAmount = *i.create.ToAccountID, i.units
	}
	if i.create.ToAmount != nil {
		data.toAmount = draftMoneyUnits(*i.create.ToAmount)
	}
	return data
}

func candidateMatchData(c model.BankImportCandidate) importMatchCandidate {
	var identity bankImportIdentity
	if len(c.Diagnostics) > 0 && json.Unmarshal(c.Diagnostics, &identity) != nil {
		identity = bankImportIdentity{}
	}
	data := importMatchData{
		accountID: c.AccountID, toAccountID: c.ToAccountID, currency: c.Currency, description: c.Description,
		date: c.Date, kind: c.Type, amount: draftMoneyUnits(c.Amount), toAmount: draftMoneyUnits(c.ToAmount), identity: identity,
	}
	if c.ToAccountID != "" && c.ToAmount == 0 {
		data.toAmount = data.amount
	}
	match := model.BankImportMatch{TransactionID: c.TransactionID, PackageID: c.PackageID, ProposalID: c.ProposalID,
		SourceAccountID: c.AccountID, DestinationAccountID: c.ToAccountID}
	return importMatchCandidate{data, match}
}

func (a importMatchData) compare(b importMatchData) string {
	sameSourceRow := a.identity.SourceRow != "" && a.identity.SourceRow == b.identity.SourceRow
	if a.accountID != b.accountID && !sameSourceRow {
		return ""
	}
	sameValues := a.accountID == b.accountID && a.date.Equal(b.date) && a.kind == b.kind && a.currency == b.currency &&
		a.amount == b.amount && a.toAccountID == b.toAccountID && a.toAmount == b.toAmount
	sameOperation := a.identity.Operation != "" && a.identity.Operation == b.identity.Operation
	sameScreenshotRow := sameSourceRow || a.identity.ScreenshotRow != "" && a.identity.ScreenshotRow == b.identity.ScreenshotRow
	differentBankOperations := a.identity.Bank != "" && a.identity.Bank == b.identity.Bank && !sameOperation
	switch {
	case (sameOperation || sameScreenshotRow) && (!sameValues || differentBankOperations):
		return "identity_conflict"
	case sameOperation:
		return "same_bank_operation"
	case sameScreenshotRow:
		return "same_screenshot_row"
	case differentBankOperations || a.identity.Screenshot != "" && a.identity.Screenshot == b.identity.Screenshot:
		return ""
	case !sameValues:
		return ""
	}
	// Matching descriptions are useful evidence. Missing text leaves the match
	// uncertain, while different readable descriptions identify separate rows.
	left, right := strings.Join(strings.Fields(a.description), " "), strings.Join(strings.Fields(b.description), " ")
	if left == "" || right == "" {
		return "same_amount_without_description"
	}
	if strings.EqualFold(left, right) {
		return "same_details"
	}
	return ""
}
