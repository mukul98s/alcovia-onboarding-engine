.PHONY: db backend frontend test restart-test build

# Start Postgres in Docker (skip if you use Postgres.app / Neon and set DATABASE_URL).
db:
	docker compose up -d postgres

# Run the Go API + job worker on :8080 (applies migrations on start).
backend:
	cd backend && go run ./cmd/server

# Run the React app on :5173 (proxies /api to :8080).
frontend:
	cd frontend && npm run dev

test:
	cd backend && go test ./...

# Kill the server at three points in a live flow; check nothing is lost or sent twice.
# Stop `make backend` first (needs port 8080). Wipes demo data.
restart-test:
	./scripts/restart-test.sh

build:
	cd backend && go build -o bin/server ./cmd/server
	cd frontend && npm run build
