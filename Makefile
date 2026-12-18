BIN := bin/deploywatch
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test lint simulate run docker compose-up compose-down helm-lint

build:
	go build -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/deploywatch

test:
	go test -race -count=1 ./...

lint:
	gofmt -l . | tee /dev/stderr | (! read)
	go vet ./...

simulate:
	go run ./cmd/deploywatch simulate

run:
	go run ./cmd/deploywatch serve

docker:
	docker build --build-arg VERSION=$(VERSION) -t deploy-watch:$(VERSION) .

compose-up:
	docker compose up --build -d
	@echo "Grafana: http://localhost:3000  deploy-watch: http://localhost:8080"

compose-down:
	docker compose down -v

helm-lint:
	helm lint charts/deploy-watch
