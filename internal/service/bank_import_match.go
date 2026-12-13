package service

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/co-wallet/backend/internal/model"
)

type importMatchData struct {
	accountID, toAccountID, currency string
	date                             time.Time
	kind                             model.TransactionType
	amount, toAmount                 int64
	identity                         bankImportIdentity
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
		item.selectRow()
	}
}

func (i *bankImportItem) match(batch, saved []importMatchCandidate, items []bankImportItem) {
	current := batch[i.Position-1].importMatchData
	matches := i.batchMatches(current, batch, items)
	// Reconciliation covers the entire statement, including applied and excluded rows.
	if i.state.AppliedProposalID != "" {
		return
	}
	matches.addSaved(current, saved)
	if i.blocked() {
		i.Matches = slices.Concat(matches.accounted, matches.conflicts, matches.exact, matches.possible)
		return
	}
	i.applyMatches(matches)
}

type bankImportMatches struct {
	conflicts, exact, accounted, possible []model.BankImportMatch
}

func (i *bankImportItem) batchMatches(current importMatchData, batch []importMatchCandidate, items []bankImportItem) bankImportMatches {
	var matches bankImportMatches
	for _, candidate := range batch {
		if candidate.Position == i.Position || candidate.accountID == "" {
			continue
		}
		other := items[candidate.Position-1]
		earlier := candidate.Position < i.Position
		eligible := !other.blocked() && earlier
		applied := other.state.AppliedProposalID != ""
		switch reason := current.compare(candidate.importMatchData); reason {
		case "identity_conflict":
			matches.conflicts = appendImportMatch(matches.conflicts, candidate, reason)
		case "same_bank_operation", "same_screenshot_row":
			if i.duplicateOf == 0 && earlier {
				i.duplicateOf = candidate.Position
			}
			// A row excluded by the user cannot displace an otherwise eligible row.
			if applied || eligible {
				matches.exact = appendImportMatch(matches.exact, candidate, reason)
			}
		case "same_values":
			if eligible || (applied && !other.blocked()) {
				matches.possible = appendImportMatch(matches.possible, candidate, reason)
			}
		}
	}
	return matches
}

func (m *bankImportMatches) addSaved(current importMatchData, saved []importMatchCandidate) {
	for _, candidate := range saved {
		reason := current.compare(candidate.importMatchData)
		if reason == "identity_conflict" && candidate.PackageID != "" && candidate.TransactionID != "" {
			reason = current.identityMatch(candidate.identity)
		}
		switch reason {
		case "identity_conflict":
			m.conflicts = appendImportMatch(m.conflicts, candidate, reason)
		case "same_bank_operation", "same_screenshot_row":
			m.accounted = appendImportMatch(m.accounted, candidate, reason)
		case "same_values":
			m.possible = appendImportMatch(m.possible, candidate, reason)
		}
	}
}

func (i *bankImportItem) applyMatches(m bankImportMatches) {
	switch {
	case i.state.Decision == model.BankImportRestore:
		i.Status, i.Matches = model.BankImportSelected, slices.Concat(m.conflicts, m.accounted, m.exact, m.possible)
	case len(m.conflicts) > 0:
		i.Status = model.BankImportNeedsClarification
		i.Reasons = []string{"source_identity_conflict"}
		i.Matches = slices.Concat(m.conflicts, m.accounted, m.possible)
	case len(m.exact) > 0:
		i.Status = model.BankImportAlreadyAccounted
		i.Reasons = []string{"repeated_input"}
		i.Matches = slices.Concat(m.exact, m.accounted, m.possible)
	case len(m.accounted) > 0:
		i.Status, i.Reasons, i.Matches = model.BankImportAlreadyAccounted, []string{"exact_duplicate"}, m.accounted
	case len(m.possible) > 0:
		i.Status, i.Reasons, i.Matches = model.BankImportPossibleDuplicate, []string{"review_duplicate"}, m.possible
	default:
		i.Status = model.BankImportSelected
	}
}

func (i bankImportItem) blocked() bool {
	return i.state.Decision == model.BankImportExclude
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
		accountID: i.create.AccountID, currency: i.group.Currency,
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
		accountID: c.AccountID, toAccountID: c.ToAccountID, currency: c.Currency,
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
	identity := a.identityMatch(b.identity)
	sameValues := a.sameValues(b)
	differentBankOperations := a.identity.Bank != "" && a.identity.Bank == b.identity.Bank && identity != "same_bank_operation"
	switch {
	case identity != "" && (!sameValues || differentBankOperations):
		return "identity_conflict"
	case identity != "":
		return identity
	case !sameValues:
		return ""
	}
	return "same_values"
}

func (a importMatchData) identityMatch(b bankImportIdentity) string {
	if a.identity.Operation != "" && a.identity.Operation == b.Operation {
		return "same_bank_operation"
	}
	if a.identity.SourceRow != "" && a.identity.SourceRow == b.SourceRow ||
		a.identity.ScreenshotRow != "" && a.identity.ScreenshotRow == b.ScreenshotRow {
		return "same_screenshot_row"
	}
	return ""
}

func (a importMatchData) sameValues(b importMatchData) bool {
	a.identity, b.identity = bankImportIdentity{}, bankImportIdentity{}
	a.date, b.date = a.date.UTC(), b.date.UTC()
	return a == b
}

func (item *bankImportItem) selectRow() {
	switch {
	case item.state.AppliedProposalID != "":
		item.Status = model.BankImportApplied
	case item.state.Decision == model.BankImportExclude:
		item.Status = model.BankImportExcluded
		item.Reasons = append(item.Reasons, "excluded_by_user")
	default:
		item.Selected = item.state.Decision == model.BankImportRestore || len(item.Matches) == 0
	}
}
