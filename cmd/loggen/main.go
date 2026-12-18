// Command loggen plays the demo deploy into a real Loki in real time, then
// announces the deploy to deploy-watch. It powers the docker-compose stack.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"time"

	"github.com/rohitgmehta029-cyber/deploy-watch/internal/demo"
	"github.com/rohitgmehta029-cyber/deploy-watch/internal/logs"
)

func main() {
	loki := flag.String("loki", envOr("LOKI_URL", "http://localhost:3100"), "Loki base URL")
	dw := flag.String("deploywatch", envOr("DEPLOYWATCH_URL", "http://localhost:8080"), "deploy-watch base URL ('' to skip)")
	token := flag.String("token", os.Getenv("DW_API_TOKEN"), "deploy-watch API token")
	lead := flag.Duration("lead", 90*time.Second, "how long to wait before the deploy happens")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	at := time.Now().Add(*lead).Truncate(time.Second)
	entries := demo.Logs(at)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Time.Before(entries[j].Time) })
	log.Printf("deploy of orders-api v2.14.0 at %s; backfilling the hour before it", at.Format(time.TimeOnly))

	i := 0
	flush := func(now time.Time) {
		j := i
		for j < len(entries) && !entries[j].Time.After(now) {
			j++
		}
		if j > i {
			if err := push(ctx, *loki, entries[i:j], at); err != nil {
				log.Printf("push: %v", err)
				return
			}
			i = j
		}
	}
	waitFor(ctx, *loki+"/ready")
	flush(time.Now())
	announced := *dw == ""
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for i < len(entries) {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if !announced && !now.Before(at) {
				announced = true
				if err := announce(ctx, *dw, *token, at); err != nil {
					log.Printf("announce: %v", err)
				} else {
					log.Printf("deploy announced to %s", *dw)
				}
			}
			flush(now)
		}
	}
	log.Printf("done: %d log lines sent", len(entries))
}

func push(ctx context.Context, base string, es []logs.Entry, at time.Time) error {
	type stream struct {
		Stream map[string]string `json:"stream"`
		Values [][2]string       `json:"values"`
	}
	byLevel := map[string]*stream{}
	for _, e := range es {
		s := byLevel[e.Level]
		if s == nil {
			s = &stream{Stream: map[string]string{"service": e.Service, "level": e.Level, "env": "demo"}}
			byLevel[e.Level] = s
		}
		line, _ := json.Marshal(map[string]any{"level": e.Level, "msg": e.Message, "stack": e.Stack, "user_id": e.UserID, "version": versionAt(e.Time, at)})

		s.Values = append(s.Values, [2]string{strconv.FormatInt(e.Time.UnixNano(), 10), string(line)})
	}
	var body struct {
		Streams []*stream `json:"streams"`
	}
	for _, s := range byLevel {
		body.Streams = append(body.Streams, s)
	}
	b, _ := json.Marshal(body)
	return post(ctx, base+"/loki/api/v1/push", "", b)
}

func announce(ctx context.Context, base, token string, at time.Time) error {
	b, _ := json.Marshal(demo.Deploy(at))
	return post(ctx, base+"/v1/deploys", token, b)
}

func post(ctx context.Context, url, token string, b []byte) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	return nil
}

func waitFor(ctx context.Context, url string) {
	for ctx.Err() == nil {
		if resp, err := http.Get(url); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(2 * time.Second)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func versionAt(t, at time.Time) string {
	if t.Before(at) {
		return "v2.13.4"
	}
	return "v2.14.0"
}
