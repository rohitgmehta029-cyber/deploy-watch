package logs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Loki reads logs from Grafana Loki's query_range API.
type Loki struct {
	BaseURL string
	// LogQL is the query template. {{service}} is replaced with the service name.
	// Default: {service="{{service}}"} |~ "(?i)(error|panic|fatal)"
	LogQL    string
	TenantID string
	Username string
	Password string
	Limit    int
	Client   *http.Client
}

// DefaultLokiQuery picks error lines for a service label.
const DefaultLokiQuery = `{service="{{service}}"} |~ "(?i)(error|panic|fatal)"`

func (l *Loki) Query(ctx context.Context, service string, from, to time.Time) ([]Entry, error) {
	q := l.LogQL
	if q == "" {
		q = DefaultLokiQuery
	}
	q = strings.ReplaceAll(q, "{{service}}", service)
	limit := l.Limit
	if limit <= 0 {
		limit = 5000
	}
	v := url.Values{}
	v.Set("query", q)
	v.Set("start", strconv.FormatInt(from.UnixNano(), 10))
	v.Set("end", strconv.FormatInt(to.UnixNano(), 10))
	v.Set("limit", strconv.Itoa(limit))
	v.Set("direction", "forward")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(l.BaseURL, "/")+"/loki/api/v1/query_range?"+v.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if l.TenantID != "" {
		req.Header.Set("X-Scope-OrgID", l.TenantID)
	}
	if l.Username != "" {
		req.SetBasicAuth(l.Username, l.Password)
	}
	c := l.Client
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("loki: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("loki: status %d", resp.StatusCode)
	}
	var body struct {
		Data struct {
			ResultType string `json:"resultType"`
			Result     []struct {
				Stream map[string]string `json:"stream"`
				Values [][2]string       `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("loki: decode: %w", err)
	}
	var out []Entry
	for _, r := range body.Data.Result {
		svc := service
		if s := r.Stream["service"]; s != "" {
			svc = s
		}
		for _, val := range r.Values {
			ns, err := strconv.ParseInt(val[0], 10, 64)
			if err != nil {
				continue
			}
			e := ParseLine(val[1], time.Unix(0, ns).UTC(), svc)
			if lvl := r.Stream["level"]; lvl != "" && e.Level == "error" {
				e.Level = strings.ToLower(lvl)
			}
			if IsError(e.Level) {
				out = append(out, e)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out, nil
}
