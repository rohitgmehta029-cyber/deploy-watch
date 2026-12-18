package config

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The config files shipped in the repo must stay valid.
func TestShippedConfigs(t *testing.T) {
	t.Setenv("LOKI_URL", "http://loki:3100")
	t.Setenv("GITHUB_TOKEN", "x")
	t.Setenv("SLACK_WEBHOOK_URL", "http://hooks.example/x")
	root := filepath.Join("..", "..")
	for _, p := range []string{"deploy-watch.example.yaml", "examples/compose/deploy-watch.yaml"} {
		t.Run(p, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(root, p))
			if err != nil {
				t.Fatal(err)
			}
			// The compose file points at a path inside the container.
			text := strings.ReplaceAll(string(raw), "/etc/deploy-watch/CODEOWNERS", filepath.Join(root, "examples/compose/CODEOWNERS"))
			text = strings.ReplaceAll(text, "./.github/CODEOWNERS", filepath.Join(root, "examples/compose/CODEOWNERS"))
			c, err := Parse(strings.NewReader(text))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Build(slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
				t.Fatal(err)
			}
		})
	}
}
