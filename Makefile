.PHONY: run build dev db db-stop clean css css-watch test preview deps keygen

# Run the application
run: web/static/css/app.css
	go run ./cmd/dispatch

# Build the binary
build: web/static/css/app.css
	go build -o bin/launchpad ./cmd/dispatch

# Rebuild the embedded stylesheet when its source classes change.
web/static/css/app.css: web/static/css/input.css $(wildcard web/templates/*/*.html web/static/js/*.js)
	$(MAKE) css

css:
	./tailwindcss -i web/static/css/input.css -o web/static/css/app.css --minify

# Watch CSS for changes
css-watch:
	./tailwindcss -i web/static/css/input.css -o web/static/css/app.css --watch

# Start database
db:
	docker compose up -d postgres

# Stop database
db-stop:
	docker compose down

# Run with auto-reload (requires air: go install github.com/air-verse/air@latest)
dev: db web/static/css/app.css
	air

# Download dependencies
deps:
	go mod tidy

# Clean build artifacts
clean:
	rm -rf bin/ tmp/

# Generate encryption and session keys
keygen:
	@echo "ENCRYPTION_KEY=$$(openssl rand -base64 32)"
	@echo "SESSION_SECRET=$$(openssl rand -base64 32)"

test:
	go test -race ./...
	go vet ./...

preview: web/static/css/app.css
	DEV_PREVIEW=true go run ./cmd/dispatch

.PHONY: ui
ui: web/static/css/app.css
	mkdir -p bin
	LAUNCHPAD_PREVIEW_FILE=$(CURDIR)/bin/launchpad.html go test -count=1 -run TestOfflinePreview ./cmd/dispatch

.PHONY: demo cloudflare cloudflare-check cloudflare-preflight cloudflare-smoke cloudflare-status cloudflare-verified verify-host
demo:
	docker compose -f compose.preview.yml up --build

cloudflare-check:
	node --env-file-if-exists=.env.cloudflare cloudflare/selfhost.mjs --check-worker

cloudflare-preflight:
	node --env-file=.env.cloudflare cloudflare/selfhost.mjs --preflight

cloudflare-smoke:
	node cloudflare/smoke.mjs https://launchpad.sixteenlabs.space

cloudflare-status:
	node cloudflare/status.mjs

cloudflare:
	node --env-file=.env.cloudflare cloudflare/selfhost.mjs


verify-host:
	sh tests/verify-host.sh

cloudflare-verified: cloudflare-preflight
	$(MAKE) verify-host
	$(MAKE) cloudflare-check
	$(MAKE) cloudflare
