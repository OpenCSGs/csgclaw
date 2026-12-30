package api

import (
	"context"
	"fmt"
	"sync"
)

const scionMaxExcerpts = 8

type scionReadRequest struct {
	Path string `json:"path"`
	scionReadRange
}

func scionReadBatchSchema() map[string]any {
	fields := map[string]any{"path": map[string]any{"type": "string", "minLength": 1}}
	addScionReadFields(fields)
	return map[string]any{
		"type": "array", "minItems": 1, "maxItems": scionMaxExcerpts,
		"description": "Ordered file ranges at one revision. Use instead of a top-level path. Errors and continuation cursors are per range.",
		"items":       map[string]any{"type": "object", "properties": fields, "required": []string{"path"}, "additionalProperties": false},
	}
}

type scionExcerpt struct {
	Path string `json:"path,omitempty"`
	*scionReadPage
	Error string `json:"error,omitempty"`
}

type scionReadBatch struct {
	Revision string         `json:"revision"`
	Results  []scionExcerpt `json:"results"`
}

// Scion read_file returns a complete file. Share it only within this request,
// never across credentials or revisions. Independent reads can run concurrently.
func readScionBatch(ctx context.Context, c scionClient, revision string, requests []scionReadRequest) (scionReadBatch, error) {
	var batch scionReadBatch
	if len(requests) == 0 || len(requests) > scionMaxExcerpts || !scionRevision.MatchString(revision) {
		return batch, fmt.Errorf("provide 1 to %d ranges and a pinned Scion revision", scionMaxExcerpts)
	}
	batch.Revision = revision
	batch.Results = make([]scionExcerpt, len(requests))
	paths := make(map[string][]int)
	// Reserve space for the JSON envelope, escaped paths and per-range cursors.
	budget := 10500 / len(requests)
	for i, r := range requests {
		if scionEncodedSize(r.Path) > budget-512 {
			batch.Results[i].Error = "path too long for this batch. Read separately"
			continue
		}
		paths[r.Path] = append(paths[r.Path], i)
	}
	var group sync.WaitGroup
	for path, indexes := range paths {
		group.Go(func() {
			raw, err := browseScion(ctx, c, "read", revision, path)
			for _, i := range indexes {
				item := &batch.Results[i]
				item.Path = path
				if err != nil {
					item.Error = err.Error()
					if scionEncodedSize(item.Error) > budget-64-scionEncodedSize(path) {
						item.Error = "Scion read failed. Inspect this path separately"
					}
					continue
				}
				text := raw.(scionText)
				if text.Binary {
					item.Error = "binary file. No text range available"
					continue
				}
				limit := min(scionPageBytes, budget-320-scionEncodedSize(path))
				page, pageErr := scionTextPageWithin(text, requests[i].scionReadRange, limit)
				if pageErr != nil {
					item.Error = pageErr.Error()
					continue
				}
				item.scionReadPage = &page
			}
		})
	}
	group.Wait()
	return batch, ctx.Err()
}
