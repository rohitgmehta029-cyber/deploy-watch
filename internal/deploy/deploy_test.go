package deploy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseGitLogNewestAuthorWins(t *testing.T) {
	out := []byte(`@@aaa111 asha@acme.dev

internal/pricing/discount.go
internal/pricing/rules.go
@@bbb222 marco@acme.dev

internal/pricing/rules.go
`)
	got := ParseGitLog(out)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if got[0].Author != "asha@acme.dev" || got[1].Author != "marco@acme.dev" || got[1].Commit != "bbb222" {
		t.Fatalf("got %+v", got)
	}
}

func TestValidateFillsDefaults(t *testing.T) {
	d := Deploy{Service: "orders-api", Version: "v2"}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if d.ID != "orders-api@v2" || d.At.IsZero() {
		t.Fatalf("got %+v", d)
	}
	if err := (&Deploy{}).Validate(); err == nil {
		t.Fatal("want error for empty deploy")
	}
}

func TestGitHubCompare(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/acme/shop/compare/old...new", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tkn" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"commits": []map[string]string{{"sha": "c1"}, {"sha": "c2"}},
			"files":   []map[string]string{{"filename": "a.go"}, {"filename": "b.go"}},
		})
	})
	mux.HandleFunc("/repos/acme/shop/commits/c1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"sha":"c1","author":{"login":"asha-k"},"commit":{"author":{"email":"asha@acme.dev"}},"files":[{"filename":"a.go"},{"filename":"b.go"}]}`))
	})
	mux.HandleFunc("/repos/acme/shop/commits/c2", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"sha":"c2","author":null,"commit":{"author":{"email":"marco@acme.dev"}},"files":[{"filename":"b.go"}]}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	g := &GitHub{Token: "tkn", BaseURL: srv.URL}
	changes, err := g.Changes(context.Background(), Deploy{Repo: "acme/shop", Commit: "new", PreviousCommit: "old"})
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Change{}
	for _, c := range changes {
		by[c.Path] = c
	}
	if by["a.go"].Author != "asha-k" || by["b.go"].Author != "marco@acme.dev" || by["b.go"].Commit != "c2" {
		t.Fatalf("got %+v", by)
	}
}
