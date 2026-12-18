package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/demo"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/watcher"
)

func TestDemoEndpoints(t *testing.T) {
	srv := httptest.NewServer(New(context.Background(), nil, "", nil).Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/v1/demo")
	if err != nil {
		t.Fatal(err)
	}
	var rep watcher.Report
	json.NewDecoder(resp.Body).Decode(&rep)
	resp.Body.Close()
	if rep.Verdict != watcher.RollbackRecommended || len(rep.Issues) != 5 {
		t.Fatalf("demo report: %s, %d issues", rep.Verdict, len(rep.Issues))
	}

	resp, _ = http.Get(srv.URL + "/")
	buf := new(strings.Builder)
	b := make([]byte, 1<<16)
	for {
		n, err := resp.Body.Read(b)
		buf.Write(b[:n])
		if err != nil {
			break
		}
	}
	resp.Body.Close()
	if !strings.Contains(buf.String(), "rollback_recommended") || !strings.Contains(buf.String(), "asha") {
		t.Fatal("index page is missing the demo result")
	}

	resp, _ = http.Post(srv.URL+"/v1/deploys", "application/json", strings.NewReader(`{}`))
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("demo mode POST: %d", resp.StatusCode)
	}
}

func TestWatchLifecycle(t *testing.T) {
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Minute)
	w, _ := demo.Watcher(at, nil)
	s := New(context.Background(), w, "s3cret", nil)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	body, _ := json.Marshal(demo.Deploy(at))
	post := func(token string) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/deploys", strings.NewReader(string(body)))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	if r := post("wrong"); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", r.StatusCode)
	}
	if r := post("s3cret"); r.StatusCode != http.StatusAccepted {
		t.Fatalf("start: %d", r.StatusCode)
	}
	if r := post("s3cret"); r.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate: %d", r.StatusCode)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := http.Get(srv.URL + "/v1/deploys/orders-api@v2.14.0")
		if err != nil {
			t.Fatal(err)
		}
		var rep watcher.Report
		json.NewDecoder(resp.Body).Decode(&rep)
		resp.Body.Close()
		if rep.Verdict == watcher.RollbackRecommended && !rep.Finished.IsZero() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("watch did not finish: %s", rep.Verdict)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
