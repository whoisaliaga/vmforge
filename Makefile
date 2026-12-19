.PHONY: build test smoke vet fmt-check demo

build:
	go build ./cmd/vmforge

test:
	go test ./...

smoke:
	VMFORGE_SMOKE=1 go test ./internal/pipeline -run Smoke -v

vet:
	go vet ./...

fmt-check:
	@files="$$(gofmt -l .)"; if [ -n "$$files" ]; then \
		printf 'Archivos sin gofmt:\n%s\n' "$$files"; \
		exit 1; \
	fi

demo: build
	@if [ -z "$${VMFORGE_CACHE_DIR:-}" ]; then \
		printf '%s\n' \
			'VMFORGE_CACHE_DIR no está definido; se omite el arranque de la VM.' \
			'Para ejecutarla: VMFORGE_CACHE_DIR="$$HOME/.cache/vmforge" make demo'; \
		GOPROXY=off go run ./cmd/vmforge validate examples/smoke.yaml; \
	else \
		go run ./cmd/vmforge build --from examples/smoke.yaml; \
	fi
