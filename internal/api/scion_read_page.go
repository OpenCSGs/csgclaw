package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Leave room for the path, revision and tool envelope below the runtime's
// ~12 KB output cut-off. A line count alone cannot bound JSON or Markdown.
const (
	scionPageBytes    = 8 * 1024
	scionDefaultLines = 100
	scionMaxLines     = 500
)

type scionReadRange struct {
	StartLine   int `json:"start_line"`
	StartColumn int `json:"start_column"`
	Limit       int `json:"limit"`
}

func addScionReadFields(fields map[string]any) {
	fields["start_line"] = map[string]any{"type": "integer", "minimum": 1, "description": "Read only. First line, starting at 1. Use next_start_line to continue."}
	fields["start_column"] = map[string]any{"type": "integer", "minimum": 1, "description": "Read only. For a split long line, copy next_start_column from the previous page. Defaults to 1."}
	fields["limit"] = map[string]any{"type": "integer", "minimum": 1, "maximum": scionMaxLines, "description": fmt.Sprintf("Read only. At most this many lines (default %d). Long lines can shorten a page.", scionDefaultLines)}
}

type scionReadPage struct {
	scionText
	StartLine       int  `json:"start_line"`
	EndLine         int  `json:"end_line"`
	TotalLines      int  `json:"total_lines"`
	HasMore         bool `json:"has_more"`
	NextStartLine   int  `json:"next_start_line,omitempty"`
	NextStartColumn int  `json:"next_start_column,omitempty"`
}

// Only paginate tool results. The file viewer, publication checks and
// comparisons with delivered artifacts must still see the original text.
func browseScionForAgent(ctx context.Context, c scionClient, op, revision, path string, r scionReadRange) (any, error) {
	if op != "read" && r != (scionReadRange{}) {
		return nil, errors.New("start_line, start_column and limit require operation=read")
	}
	result, err := browseScion(ctx, c, op, revision, path)
	if err != nil || op != "read" {
		return result, err
	}
	text := result.(scionText)
	if text.Binary {
		return text, nil
	}
	return scionTextPage(text, r)
}

func scionTextPage(text scionText, r scionReadRange) (scionReadPage, error) {
	return scionTextPageWithin(text, r, scionPageBytes)
}

func scionTextPageWithin(text scionText, r scionReadRange, budget int) (scionReadPage, error) {
	if text.Content == nil || text.Truncated {
		return scionReadPage{}, errors.New("Scion did not return the complete source text. Report the missing file content before proceeding")
	}
	if r.StartLine < 0 || r.StartColumn < 0 || r.Limit < 0 || r.Limit > scionMaxLines {
		return scionReadPage{}, errors.New("invalid Scion read range")
	}
	if r.Limit == 0 {
		r.Limit = scionDefaultLines
	}
	r.StartLine, r.StartColumn = max(1, r.StartLine), max(1, r.StartColumn)
	s := *text.Content
	page := scionReadPage{scionText: text, StartLine: r.StartLine, TotalLines: strings.Count(s, "\n")}
	if s != "" && !strings.HasSuffix(s, "\n") {
		page.TotalLines++
	}
	if r.StartLine > max(1, page.TotalLines) {
		return scionReadPage{}, fmt.Errorf("start_line exceeds the file's %d lines", page.TotalLines)
	}
	for i := 1; i < r.StartLine; i++ {
		_, s, _ = strings.Cut(s, "\n")
	}
	for i := 1; i < r.StartColumn; i++ {
		if s == "" || s[0] == '\n' {
			return scionReadPage{}, errors.New("start_column exceeds the requested line")
		}
		_, size := utf8.DecodeRuneInString(s)
		s = s[size:]
	}
	if s == "" && r.StartColumn > 1 {
		return scionReadPage{}, errors.New("start_column exceeds the requested line")
	}
	end, remaining, lineNum := 0, budget, r.StartLine
	for line := range strings.Lines(s) {
		if lineNum-r.StartLine >= r.Limit || len(line) > remaining {
			break
		}
		size := scionEncodedSize(line)
		if size > remaining {
			break
		}
		remaining -= size
		end += len(line)
		page.EndLine = lineNum
		lineNum++
	}
	if end == 0 && s != "" {
		// A single oversized line still has to make progress. Columns
		// count Unicode characters, so a retry never splits a rune.
		end = min(len(s), budget)
		for {
			for end < len(s) && !utf8.RuneStart(s[end]) {
				end--
			}
			if scionEncodedSize(s[:end]) <= budget {
				break
			}
			end /= 2
		}
		page.EndLine, page.NextStartLine = r.StartLine, r.StartLine
		page.NextStartColumn = r.StartColumn + utf8.RuneCountInString(s[:end])
	}
	content := s[:end]
	page.Content = &content
	page.HasMore = end < len(s)
	page.Truncated = page.HasMore
	if page.HasMore && page.NextStartLine == 0 {
		page.NextStartLine = page.EndLine + 1
	}
	return page, nil
}

func scionEncodedSize(s string) int {
	data, _ := json.Marshal(s)
	return len(data) - 2
}
