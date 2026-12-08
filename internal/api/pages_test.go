package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestListAllFollowsPagesAndBoundsThem(t *testing.T) {
	served := 0
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		served++
		cursor := r.URL.Query().Get("cursor")
		switch cursor {
		case "":
			_, _ = w.Write([]byte(`{"data":[{"id":"v1"}],"nextCursor":"p2"}`))
		case "p2":
			_, _ = w.Write([]byte(`{"data":[{"id":"v2"}],"nextCursor":""}`))
		}
	})
	vaults, err := New(srv.URL, "oc_k").Vaults(t.Context())
	if err != nil || len(vaults) != 2 || vaults[1].ID != "v2" || served != 2 {
		t.Fatalf("vaults %v, err %v, %d calls", vaults, err, served)
	}

	n := 0
	srv = serve(t, func(w http.ResponseWriter, _ *http.Request) {
		n++
		_, _ = fmt.Fprintf(w, `{"data":[],"nextCursor":"c%d"}`, n)
	})
	if _, err := New(srv.URL, "oc_k").Vaults(t.Context()); err == nil || !strings.Contains(err.Error(), "pages") {
		t.Fatalf("an endless list ended with %v", err)
	}
	if n != maxPages {
		t.Errorf("walked %d pages, want the bound %d", n, maxPages)
	}
}

func TestAnEmptyListIsAnEmptySlice(t *testing.T) {
	c, _ := recorder(t, map[string]string{"GET /v2/vaults": `{"data":[],"nextCursor":null}`})
	vaults, err := c.Vaults(t.Context())
	if err != nil || vaults == nil {
		t.Fatalf("vaults = %#v, err %v: want [] so JSON prints []", vaults, err)
	}
}
