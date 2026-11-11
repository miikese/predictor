.PHONY: up down test lint probe sync import-example

up:
	docker compose up -d --build

down:
	docker compose down

test:
	go test ./...
	pytest

lint:
	golangci-lint run
	ruff check .

probe:
	docker compose run --rm backend provider-probe

sync:
	docker compose run --rm backend sync

import-example:
	docker compose run --rm -v "$(PWD)/testdata:/imports:ro" backend import-csv --file /imports/football-data-sample.csv --league "Sample League" --country "Example" --country-code EX --season 2025
