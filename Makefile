VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/juanandresdavila/modbus-mapper/internal/version.value=$(VERSION)

.PHONY: test build linux hooks scan clean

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

# Escanea el historial completo: secretos (reglas por defecto de gitleaks) y
# direcciones IP privadas (regla propia de .gitleaks.toml). El hook corta lo que
# entra; esto revisa lo que ya esta. Correr antes de publicar el repositorio.
scan:
	@command -v gitleaks >/dev/null || { echo "falta gitleaks: brew install gitleaks"; exit 1; }
	gitleaks git --no-banner --redact -v

clean:
	rm -rf bin/
