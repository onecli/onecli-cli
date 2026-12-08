package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
)

// maxPages bounds a listing, so a server that keeps answering with a
// cursor cannot keep the CLI looping.
const maxPages = 100

// listAll reads every page of a /v2 list.
func listAll[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	rows := []T{}
	q := url.Values{}
	maps.Copy(q, query)
	q.Set("limit", "100")
	seen := map[string]bool{}
	for range maxPages {
		var page struct {
			Data       []T     `json:"data"`
			NextCursor *string `json:"nextCursor"`
		}
		if err := c.do(ctx, request{method: http.MethodGet, path: path + "?" + q.Encode()}, &page); err != nil {
			return nil, err
		}
		rows = append(rows, page.Data...)
		if page.NextCursor == nil || *page.NextCursor == "" {
			return rows, nil
		}
		cursor := *page.NextCursor
		if seen[cursor] {
			return nil, errors.New("the server sent the same page cursor twice")
		}
		seen[cursor] = true
		q.Set("cursor", cursor)
	}
	return nil, fmt.Errorf("more than %d pages: narrow the list", maxPages)
}

func esc(id string) string { return url.PathEscape(id) }
