package service

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

type importControlKey struct {
	model.BankImportGroup
	screenshot string
}

func bankImportControls(input []model.BankImportControl) (map[importControlKey]int64, error) {
	controls := make(map[importControlKey]int64, len(input))
	for _, control := range input {
		key := importControlKey{control.BankImportGroup, control.ScreenshotID}
		key.Currency = strings.ToUpper(strings.TrimSpace(key.Currency))
		_, exists := controls[key]
		amount, valid := bankImportControlUnits(control.Amount)
		if exists || !valid || !key.Type.IsValid() || !validCurrencyCode(key.Currency) || !validImportText(key.screenshot, 128) {
			return nil, fmt.Errorf("invalid or repeated bank control total: %w", apperr.ErrValidation)
		}
		controls[key] = amount
	}
	return controls, nil
}

func bankImportControlUnits(text string) (int64, bool) {
	integer, decimal, hasDecimal := strings.Cut(strings.TrimSpace(text), ".")
	if len(integer) == 0 || len(integer) > 13 || len(decimal) > 4 || hasDecimal && decimal == "" ||
		strings.IndexFunc(integer+decimal, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return 0, false
	}
	whole, err := strconv.ParseInt(integer+decimal+strings.Repeat("0", 4-len(decimal)), 10, 64)
	return whole, err == nil
}

type importAmount struct {
	count int
	units int64
}

func (a *importAmount) add(units int64) {
	a.count++
	a.units += units
}

func (a importAmount) result() model.BankImportAmount {
	return model.BankImportAmount{Count: a.count, Amount: formatImportUnits(a.units)}
}

func formatImportUnits(units int64) string {
	if units < 0 {
		return "-" + formatImportUnits(-units)
	}
	return fmt.Sprintf("%d.%04d", units/10000, units%10000)
}

type importTotals struct {
	recognized, accounted, excluded, selected importAmount
}

func summarizeBankImport(items []bankImportItem, controls map[importControlKey]int64) ([]model.BankImportTotals, []model.BankImportReconciliation) {
	totals := make(map[model.BankImportGroup]importTotals)
	for _, item := range items {
		if item.group.Currency == "" || item.group.Type == "" {
			continue
		}
		group := totals[item.group]
		if item.units != 0 {
			group.recognized.add(item.units)
			switch item.Status {
			case model.BankImportAlreadyAccounted:
				group.accounted.add(item.units)
			case model.BankImportExcluded:
				group.excluded.add(item.units)
			}
			if item.Selected && item.create != nil {
				group.selected.add(item.units)
			}
		}
		totals[item.group] = group
	}
	result := make([]model.BankImportTotals, 0, len(totals))
	reconciliations := make([]model.BankImportReconciliation, 0, len(totals)+len(controls))
	batchControls := make(map[model.BankImportGroup]bool)
	for key, amount := range controls {
		reconciliations = append(reconciliations, reconcileBankImport(items, key, amount))
		if key.screenshot == "" {
			batchControls[key.BankImportGroup] = true
		}
	}
	for group, amounts := range totals {
		result = append(result, model.BankImportTotals{
			BankImportGroup: group, Recognized: amounts.recognized.result(), AlreadyAccounted: amounts.accounted.result(),
			Excluded: amounts.excluded.result(), Selected: amounts.selected.result(),
		})
		if !batchControls[group] {
			reconciliations = append(reconciliations, model.BankImportReconciliation{BankImportGroup: group, Status: "unavailable"})
		}
	}
	if len(reconciliations) == 0 {
		reconciliations = append(reconciliations, model.BankImportReconciliation{Status: "unavailable"})
	}
	slices.SortFunc(result, func(a, b model.BankImportTotals) int {
		return compareImportGroups(a.BankImportGroup, b.BankImportGroup)
	})
	slices.SortFunc(reconciliations, func(a, b model.BankImportReconciliation) int {
		if byGroup := compareImportGroups(a.BankImportGroup, b.BankImportGroup); byGroup != 0 {
			return byGroup
		}
		return strings.Compare(a.ScreenshotID, b.ScreenshotID)
	})
	return result, reconciliations
}

func compareImportGroups(a, b model.BankImportGroup) int {
	if byCurrency := strings.Compare(a.Currency, b.Currency); byCurrency != 0 {
		return byCurrency
	}
	return strings.Compare(string(a.Type), string(b.Type))
}

func reconcileBankImport(items []bankImportItem, key importControlKey, bank int64) model.BankImportReconciliation {
	result := model.BankImportReconciliation{BankImportGroup: key.BankImportGroup, ScreenshotID: key.screenshot, BankAmount: formatImportUnits(bank)}
	var recognized int64
	var covered, incomplete bool
	seen := make(map[int]bool)
	for _, item := range items {
		if key.screenshot != "" && item.ScreenshotID != key.screenshot {
			continue
		}
		covered = true
		if item.group.Currency != "" && item.group.Currency != key.Currency || item.group.Type != "" && item.group.Type != key.Type {
			continue
		}
		if item.units == 0 || item.group != key.BankImportGroup || slices.Contains(item.Reasons, "source_identity_conflict") {
			incomplete = true
			continue
		}
		if key.screenshot == "" && item.Status == model.BankImportPossibleDuplicate && slices.ContainsFunc(item.Matches, func(m model.BankImportMatch) bool { return m.Position > 0 }) {
			incomplete = true
		}
		position := item.Position
		if item.duplicateOf > 0 && (key.screenshot == "" || item.ScreenshotID == items[item.duplicateOf-1].ScreenshotID) {
			position = item.duplicateOf
		}
		if !seen[position] {
			recognized += item.units
			seen[position] = true
		}
	}
	result.RecognizedAmount = formatImportUnits(recognized)
	if !covered || incomplete {
		result.Status = "incomplete"
		return result
	}
	result.Difference = formatImportUnits(recognized - bank)
	result.Status = "matched"
	if recognized != bank {
		result.Status = "mismatch"
	}
	return result
}
