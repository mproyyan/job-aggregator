.PHONY: test vet build sqlc up down logs verify-specs

test:
	go test -race ./...

vet:
	go vet ./...

build:
	go build -o bin/server ./cmd/server

sqlc:
	go run github.com/sqlc-dev/sqlc/cmd/sqlc@latest generate

up:
	docker compose up -d --build

down:
	docker compose down

logs:
	docker compose logs -f --tail=100

verify-specs:
	API_ANYTHING_LOCAL_ONLY=1 API_ANYTHING_PLAINTEXT=1 npx -y api-anything@0.7.0 verify glints jobstreet
