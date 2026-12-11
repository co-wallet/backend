package mcphandler

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/co-wallet/backend/internal/model"
)

type tagLister interface {
	List(ctx context.Context, userID, query string) ([]model.TagWithCount, error)
}

type tag struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Hidden bool   `json:"hidden" jsonschema:"Whether the tag is hidden by the connected user's visibility preference."`
}

type tagList struct {
	Tags []tag `json:"tags"`
}

func registerTagsTool(server *mcp.Server, tags tagLister) {
	registerTool(server, &mcp.Tool{
		Name:        "list_tags",
		Description: "List the tags in the connected user's co-wallet catalog with their visibility preferences.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, userID string, _ struct{}) (tagList, error) {
		items, err := tags.List(ctx, userID, "")
		if err != nil {
			return tagList{}, err
		}
		out := tagList{Tags: make([]tag, len(items))}
		for i, item := range items {
			out.Tags[i] = tag{ID: item.ID, Name: item.Name, Hidden: item.Hidden}
		}
		return out, nil
	})
}
