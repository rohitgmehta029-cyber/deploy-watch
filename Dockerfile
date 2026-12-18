FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/deploywatch ./cmd/deploywatch \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/loggen ./cmd/loggen

# git is needed for the git change source and git blame.
FROM alpine:3.22
RUN apk add --no-cache git ca-certificates && adduser -D -u 10001 app
COPY --from=build /out/ /usr/local/bin/
USER app
EXPOSE 8080
ENTRYPOINT ["deploywatch"]
CMD ["serve"]
