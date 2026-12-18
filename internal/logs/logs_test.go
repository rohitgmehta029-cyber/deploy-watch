package logs

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseLineJSONAndPlain(t *testing.T) {
	ts := time.Unix(100, 0)
	e := ParseLine(`{"level":"ERROR","msg":"boom","stack":"s","user_id":"u1","time":"2026-12-18T10:00:00Z"}`, ts, "svc")
	if e.Level != "error" || e.Message != "boom" || e.Stack != "s" || e.UserID != "u1" || e.Time.Year() != 2026 {
		t.Fatalf("json: %+v", e)
	}
	p := ParseLine("  plain failure  ", ts, "svc")
	if p.Message != "plain failure" || p.Time != ts {
		t.Fatalf("plain: %+v", p)
	}
}

func TestLokiQueryRange(t *testing.T) {
	var gotQuery, gotTenant string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/loki/api/v1/query_range" {
			w.WriteHeader(404)
			return
		}
		gotQuery = r.URL.Query().Get("query")
		gotTenant = r.Header.Get("X-Scope-OrgID")
		ns := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC).UnixNano()
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"streams","result":[
		  {"stream":{"service":"orders"},"values":[
		    ["%d","{\"level\":\"error\",\"msg\":\"second\"}"],
		    ["%d","{\"level\":\"info\",\"msg\":\"not an error\"}"]]},
		  {"stream":{"service":"orders","level":"panic"},"values":[["%d","first"]]}]}}`, ns+2, ns+3, ns+1)
	}))
	defer srv.Close()
	l := &Loki{BaseURL: srv.URL, TenantID: "team-a"}
	got, err := l.Query(context.Background(), "orders", time.Now().Add(-time.Hour), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if gotQuery != `{service="orders"} |~ "(?i)(error|panic|fatal)"` || gotTenant != "team-a" {
		t.Fatalf("query %q tenant %q", gotQuery, gotTenant)
	}
	if len(got) != 2 || got[0].Message != "first" || got[0].Level != "panic" || got[1].Message != "second" {
		t.Fatalf("entries %+v", got)
	}
}

func TestFileSource(t *testing.T) {
	p := filepath.Join(t.TempDir(), "app.jsonl")
	os.WriteFile(p, []byte(`{"time":"2026-12-18T10:00:00Z","service":"a","level":"error","msg":"in"}
{"time":"2026-12-18T09:00:00Z","service":"a","level":"error","msg":"too early"}
{"time":"2026-12-18T10:00:05Z","service":"b","level":"error","msg":"other service"}
{"time":"2026-12-18T10:00:06Z","service":"a","level":"warn","msg":"warning"}
not json at all
`), 0o600)
	from := time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC)
	got, err := (&File{Path: p}).Query(context.Background(), "a", from, from.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Message != "in" {
		t.Fatalf("got %+v", got)
	}
}
