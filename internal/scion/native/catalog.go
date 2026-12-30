// Package native handles discovery on one delegated Scion MCP session.
// It has no dependency on conversation storage, issue state or the Agent runtime.
package native

import (
	"context"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Catalog lives only as long as this request. The server may change both its
// schema and the caller's permissions between successive turns.
type Catalog struct {
	Session  *mcp.ClientSession
	ReadOnly bool
	Exclude  func(string) bool
}

func (c Catalog) scan(ctx context.Context, visit func(*mcp.Tool) bool) error {
	for tool, err := range c.Session.Tools(ctx, nil) {
		if err != nil {
			return err
		}
		if c.ReadOnly && (tool.Annotations == nil || !tool.Annotations.ReadOnlyHint) {
			continue
		}
		if c.Exclude != nil && c.Exclude(tool.Name) {
			continue
		}
		if !visit(tool) {
			break
		}
	}
	return nil
}

func (c Catalog) Search(ctx context.Context, query string) ([]string, error) {
	query = strings.ToLower(query)
	names := []string{}
	err := c.scan(ctx, func(tool *mcp.Tool) bool {
		if query == "" || strings.Contains(strings.ToLower(tool.Name+" "+tool.Description), query) {
			names = append(names, tool.Name)
		}
		return true
	})
	slices.Sort(names)
	return names, err
}

// Lookup retrieves several independent schemas in one traversal, including
// paginated servers. Missing and unauthorized names both have nil values.
func (c Catalog) Lookup(ctx context.Context, names ...string) (map[string]*mcp.Tool, error) {
	selected := make(map[string]*mcp.Tool, len(names))
	for _, name := range names {
		selected[name] = nil
	}
	remaining := len(selected)
	err := c.scan(ctx, func(tool *mcp.Tool) bool {
		if value, want := selected[tool.Name]; want && value == nil {
			selected[tool.Name] = tool
			remaining--
		}
		return remaining > 0
	})
	return selected, err
}
