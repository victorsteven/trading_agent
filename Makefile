# The migrate targets change the PostgreSQL memory. DATABASE_URL comes from
# the environment or from .env. migrate-create and migrate-status need the
# goose command: go install github.com/pressly/goose/v3/cmd/goose@latest

MIGRATIONS_DIR = ./migrations

# Create a new migration file. Example: make migrate-create name=add_x_to_runs
migrate-create:
	@if [ -z "$(name)" ]; then \
		echo "Please provide a name for the migration. Example: make migrate-create name=add_x_to_runs"; \
		exit 1; \
	fi
	goose -dir=$(MIGRATIONS_DIR) create $(name) sql

# Apply every migration that is not applied yet
migrate-up:
	go run ./cmd/trading_agent --migration

# Roll back the latest migration
migrate-down:
	go run ./cmd/trading_agent --rollback-migration

# Show which migrations are applied
migrate-status:
	@url=$${DATABASE_URL:-$$(sed -n 's/^DATABASE_URL=//p' .env 2>/dev/null)}; \
	if [ -z "$$url" ]; then echo "DATABASE_URL is not set"; exit 1; fi; \
	goose -dir=$(MIGRATIONS_DIR) postgres "$$url" status

# Run the behaviour scenarios of test/bdd/features and print them
test-bdd:
	go test ./test/bdd/ -count=1 -v

.PHONY: migrate-create migrate-up migrate-down migrate-status test-bdd
