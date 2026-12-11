package mcphandler

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/model"
)

type categoryFilter struct {
	Type model.CategoryType `json:"type" jsonschema:"Category type: expense or income."`
}

type category struct {
	ID     string             `json:"id"`
	Name   string             `json:"name"`
	Type   model.CategoryType `json:"type"`
	Hidden bool               `json:"hidden"`
}

type categoryList struct {
	Categories []category `json:"categories"`
}

func registerCategoryTools(server *mcp.Server, categories categoryLister) {
	registerTool(server, &mcp.Tool{
		Name: "list_categories", Description: "List expense or income categories in the connected user's co-wallet catalog with their visibility preferences.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, input categoryFilter) (categoryList, error) {
		if !input.Type.IsValid() {
			return categoryList{}, fmt.Errorf("type must be expense or income: %w", apperr.ErrValidation)
		}
		visible, err := categories.List(ctx, userID, input.Type)
		if err != nil {
			return categoryList{}, err
		}
		out := categoryList{Categories: make([]category, 0, len(visible))}
		for _, item := range visible {
			out.Categories = append(out.Categories, category{ID: item.ID, Name: item.Name, Type: item.Type, Hidden: item.Hidden})
		}
		return out, nil
	})
}
