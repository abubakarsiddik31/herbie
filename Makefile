.PHONY: up down backend frontend check race fe-check desktop-check desktop-dev

up:
	docker compose -f deploy/docker-compose.yml up -d
down:
	docker compose -f deploy/docker-compose.yml down
backend:
	cd backend && go run ./cmd/server
frontend:
	cd frontend && npm run dev
check:
	cd backend && go fmt ./... && go build ./... && go vet ./... && go test ./...
race:
	cd backend && go test -race ./internal/httpapi ./internal/workflow ./internal/chat ./internal/ingest ./internal/storage
fe-check:
	cd frontend && npm run check
desktop-check:
	desktop/scripts/check.sh
desktop-dev:
	cd desktop && npm run dev
