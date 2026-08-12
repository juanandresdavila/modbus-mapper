VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/juanandresdavila/modbus-mapper/internal/version.value=$(VERSION)

.PHONY: test build linux hooks clean

test:
	go test ./...

build:
	go build -ldflags "$(LDFLAGS)" -o bin/modbus-mapper ./cmd/modbus-mapper

# Binario para el servidor. Sin cgo: estatico y portable.
linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" \
		-o bin/modbus-mapper-linux-amd64 ./cmd/modbus-mapper

# Instala el hook que evita publicar datos de una red real. Correr al clonar.
hooks:
	git config core.hooksPath scripts/hooks
	@echo "hook de pre-commit instalado"

clean:
	rm -rf bin/
