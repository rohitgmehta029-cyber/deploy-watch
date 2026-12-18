package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/demo"
)

func TestPushFormat(t *testing.T) {
	var got struct {
		Streams []struct {
			Stream map[string]string `json:"stream"`
			Values [][2]string       `json:"values"`
		} `json:"streams"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/loki/api/v1/push" {
			t.Errorf("path %s", r.URL.Path)
		}
		json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	at := time.Now()
	es := demo.Logs(at)[:20]
	if err := push(context.Background(), srv.URL, es, at); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, s := range got.Streams {
		if s.Stream["service"] != "orders-api" || s.Stream["level"] == "" {
			t.Fatalf("labels %v", s.Stream)
		}
		n += len(s.Values)
	}
	if n != 20 {
		t.Fatalf("pushed %d lines", n)
	}
}
