# modbus-mapper — plan de implementación

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Escribir en Go un gateway Modbus TCP multiequipo declarativo: cada equipo se describe en un YAML, el runtime no conoce ninguno en particular, y dos equipos de ejemplo (uno chico y uno grande) ejercitan sus capacidades principales.

**Architecture:** Un proceso, una goroutine de poleo por equipo, un datastore unificado en memoria, y tres consumidores de ese datastore (servidor Modbus de solo lectura, SQLite, HTTP). Todo lo específico de cada equipo vive en un YAML; el código no conoce ningún equipo en particular.

**Tech Stack:** Go 1.26, `gopkg.in/yaml.v3`, `modernc.org/sqlite`. El protocolo Modbus (cliente y servidor) se implementa sobre `net` de la stdlib.

Spec: [`docs/superpowers/specs/2026-08-12-modbus-mapper-design.md`](../specs/2026-08-12-modbus-mapper-design.md)

## Global Constraints

- **Go 1.26+.** Verificado disponible: `go1.26.4 darwin/arm64`.
- **SQLite debe ser `modernc.org/sqlite`**, no `mattn/go-sqlite3`. El segundo requiere cgo, y con cgo se pierde la compilación cruzada — que es la razón de ser de todo esto. Con modernc, `GOOS=linux GOARCH=amd64 go build` produce un binario estático desde la Mac.
- **Sin funciones Modbus de escritura, nunca.** El servidor implementa FC01, FC03 y FC04 y nada más. En equipos reales suele haber coils cableados a comandos (apertura y cierre de interruptores, arranque de motores, entre otros): con un servidor que no escribe, un tag mal configurado no puede disparar nada, por construcción.
- **Nunca testear contra equipos reales.** Todos los tests corren contra servidores falsos levantados en el propio test.
- **Idioma:** identificadores en inglés (idiomático en Go), sin excepciones — nombres de test incluidos. Comentarios, mensajes de error, salida al usuario, documentación y commits en castellano.
- **Autoría de commits:** único autor Juan Andres Davila Delgado. Sin trailers `Co-Authored-By`, sin líneas "Generated with".
- **Los reintentos internos van siempre en 0.** Gotcha de la versión Python que este proyecto reemplaza: cada lectura fallada costaba 12 s (4 intentos × 3 s) y el ciclo se iba a 180 s.

### Decisión sobre el cliente Modbus

El spec dejaba abierta la elección de librería cliente. **Se resuelve implementándolo sobre la stdlib**, por tres razones:

1. Ya escribimos el servidor a mano, y comparten el encuadre de frames (MBAP + PDU). Reusar el mismo paquete es menos código total que servidor propio + librería cliente.
2. El bug que costó horas de datos en la versión anterior fue exactamente no poder controlar el socket desde afuera de la librería. `net.Conn` con deadlines explícitos elimina esa clase de bug.
3. Solo se necesitan FC01/FC03/FC04 sobre TCP. Son ~150 líneas.

Si en algún momento hace falta Modbus RTU o serial, ahí sí conviene una librería — la interfaz `Conn` de la Tarea 3 permite cambiarla sin tocar el resto.

## File Structure

| Archivo | Responsabilidad |
|---|---|
| `go.mod`, `Makefile` | Módulo y compilación cruzada |
| `cmd/modbus-mapper/main.go` | CLI: `serve`, `version` |
| `internal/mbtcp/frame.go` | Codificar/decodificar MBAP + PDU. Compartido cliente y servidor |
| `internal/mbtcp/client.go` | Cliente TCP con deadlines explícitos; distingue `LinkDown` de `SlaveError` |
| `internal/mbtcp/server.go` | Servidor TCP de solo lectura sobre un `Source` |
| `internal/mbtcp/testserver.go` | Equipo falso configurable, para tests |
| `internal/device/types.go` | Decodificación de tipos y órdenes de bytes |
| `internal/device/device.go` | Modelo `Device` y `Variable` |
| `internal/device/blocks.go` | Agrupación de variables en lecturas contiguas |
| `internal/config/config.go` | Parseo del YAML |
| `internal/config/validate.go` | Validaciones de arranque |
| `internal/store/store.go` | Datastore unificado, layouts compacto y espejo |
| `internal/history/history.go` | Esquema SQLite, latido, cortes, evidencia |
| `internal/poller/state.go` | Máquina de gracia, microcortes y cortes. Sin I/O |
| `internal/poller/poller.go` | Ciclo de poleo, reconexión, watchdog |
| `internal/web/web.go` | API JSON y panel |
| `internal/web/templates/*.html` | Plantillas embebidas |
| `equipos/ejemplo-ambiental.yaml`, `equipos/ejemplo-proteccion.yaml` | Equipos de ejemplo (el resto de `equipos/` está gitignoreado) |
| `deploy/modbus-mapper.service` | Unit de systemd |

---

### Task 1: Esqueleto del módulo y CLI

**Files:**
- Create: `go.mod`, `Makefile`, `cmd/modbus-mapper/main.go`, `internal/version/version.go`
- Test: `internal/version/version_test.go`

**Interfaces:**
- Produces: `version.String() string`

- [ ] **Step 1: Crear el módulo**

```bash
go mod init github.com/juanandresdavila/modbus-mapper
```

- [ ] **Step 2: Escribir el test que falla**

`internal/version/version_test.go`:
```go
package version

import "testing"

func TestStringNotEmpty(t *testing.T) {
	if String() == "" {
		t.Fatal("la version no puede ser vacia")
	}
}
```

- [ ] **Step 3: Correr el test y verificar que falla**

Run: `go test ./internal/version/`
Expected: FAIL, `undefined: String`

- [ ] **Step 4: Implementar**

`internal/version/version.go`:
```go
// Package version expone la version del binario, inyectable al compilar.
package version

// El Makefile lo pisa con -ldflags. Si se renombra esta variable hay que
// actualizar tambien la ruta del -ldflags, o la inyeccion falla en silencio:
// el binario compila igual y reporta "dev" para siempre.
var value = "dev"

func String() string { return value }
```

- [ ] **Step 5: Correr el test y verificar que pasa**

Run: `go test ./internal/version/`
Expected: PASS

- [ ] **Step 6: CLI mínima**

`cmd/modbus-mapper/main.go`:
```go
// Command modbus-mapper: gateway Modbus multiequipo.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/juanandresdavila/modbus-mapper/internal/version"
)

func main() {
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "uso: modbus-mapper <comando> [opciones]\n\ncomandos:\n"+
			"  serve    polea los equipos y publica el mapa unificado\n"+
			"  version  muestra la version\n")
	}
	if len(os.Args) < 2 {
		flag.Usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println(version.String())
	case "serve":
		fmt.Fprintln(os.Stderr, "serve todavia no implementado")
		os.Exit(1)
	default:
		flag.Usage()
		os.Exit(2)
	}
}
```

- [ ] **Step 7: Makefile con compilación cruzada**

`Makefile`:
```makefile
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
```

- [ ] **Step 8: Verificar que compila para Linux**

Run: `make linux && file bin/modbus-mapper-linux-amd64`
Expected: `ELF 64-bit LSB executable, x86-64, statically linked`

- [ ] **Step 9: Commit**

```bash
git add go.mod Makefile cmd internal/version
git commit -m "Esqueleto del binario Go con compilacion cruzada a Linux"
```

---

### Task 2: Encuadre de frames Modbus TCP

**Files:**
- Create: `internal/mbtcp/frame.go`
- Test: `internal/mbtcp/frame_test.go`

**Interfaces:**
- Produces:
  - `EncodeRequest(txID uint16, unit byte, pdu []byte) []byte`
  - `DecodeHeader(buf []byte) (txID uint16, length uint16, unit byte, err error)`
  - `ReadFrame(r io.Reader) (txID uint16, unit byte, pdu []byte, err error)`
  - `ErrShortFrame`, `ErrBadProtocol` (valores de error)

- [ ] **Step 1: Escribir los tests que fallan**

`internal/mbtcp/frame_test.go`:
```go
package mbtcp

import (
	"bytes"
	"errors"
	"testing"
)

func TestEncodeRequest(t *testing.T) {
	// FC03, addr 0, count 1, unit 1, txID 1.
	pdu := []byte{0x03, 0x00, 0x00, 0x00, 0x01}
	got := EncodeRequest(1, 1, pdu)
	want := []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x06, 0x01, 0x03, 0x00, 0x00, 0x00, 0x01}
	if !bytes.Equal(got, want) {
		t.Fatalf("frame incorrecto\n got: % x\nwant: % x", got, want)
	}
}

func TestReadFrameResponse(t *testing.T) {
	// Respuesta FC03 con un registro de valor 0x1234.
	raw := []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x05, 0x01, 0x03, 0x02, 0x12, 0x34}
	txID, unit, pdu, err := ReadFrame(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("error inesperado: %v", err)
	}
	if txID != 1 || unit != 1 {
		t.Fatalf("txID/unit incorrectos: %d/%d", txID, unit)
	}
	if !bytes.Equal(pdu, []byte{0x03, 0x02, 0x12, 0x34}) {
		t.Fatalf("pdu incorrecta: % x", pdu)
	}
}

func TestReadFrameInvalidProtocol(t *testing.T) {
	// El identificador de protocolo (bytes 2-3) debe ser 0.
	raw := []byte{0x00, 0x01, 0x00, 0x09, 0x00, 0x05, 0x01, 0x03, 0x02, 0x12, 0x34}
	if _, _, _, err := ReadFrame(bytes.NewReader(raw)); !errors.Is(err, ErrBadProtocol) {
		t.Fatalf("se esperaba ErrBadProtocol, hubo: %v", err)
	}
}

func TestReadFrameTruncated(t *testing.T) {
	raw := []byte{0x00, 0x01, 0x00}
	if _, _, _, err := ReadFrame(bytes.NewReader(raw)); err == nil {
		t.Fatal("un frame truncado tiene que dar error")
	}
}
```

- [ ] **Step 2: Correr los tests y verificar que fallan**

Run: `go test ./internal/mbtcp/`
Expected: FAIL, `undefined: EncodeRequest`

- [ ] **Step 3: Implementar**

`internal/mbtcp/frame.go`:
```go
// Package mbtcp implementa Modbus TCP sobre la stdlib: encuadre de frames,
// cliente de solo lectura y servidor de solo lectura.
//
// El encuadre (MBAP) son 7 bytes: transaction id (2), protocol id (2, siempre 0),
// longitud (2, cuenta el unit id y la PDU) y unit id (1).
package mbtcp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

var (
	ErrShortFrame  = errors.New("frame Modbus incompleto")
	ErrBadProtocol = errors.New("identificador de protocolo distinto de cero")
)

const headerLen = 7

// EncodeRequest arma un frame Modbus TCP completo a partir de la PDU.
func EncodeRequest(txID uint16, unit byte, pdu []byte) []byte {
	buf := make([]byte, headerLen+len(pdu))
	binary.BigEndian.PutUint16(buf[0:], txID)
	binary.BigEndian.PutUint16(buf[2:], 0) // protocolo Modbus
	binary.BigEndian.PutUint16(buf[4:], uint16(len(pdu)+1))
	buf[6] = unit
	copy(buf[headerLen:], pdu)
	return buf
}

// DecodeHeader interpreta los 7 bytes de cabecera.
func DecodeHeader(buf []byte) (txID, length uint16, unit byte, err error) {
	if len(buf) < headerLen {
		return 0, 0, 0, ErrShortFrame
	}
	if binary.BigEndian.Uint16(buf[2:]) != 0 {
		return 0, 0, 0, ErrBadProtocol
	}
	txID = binary.BigEndian.Uint16(buf[0:])
	length = binary.BigEndian.Uint16(buf[4:])
	unit = buf[6]
	return txID, length, unit, nil
}

// ReadFrame lee un frame completo. La longitud declarada en la cabecera dice
// cuanto falta leer, asi que no hace falta adivinar ni leer "hasta que corte".
func ReadFrame(r io.Reader) (txID uint16, unit byte, pdu []byte, err error) {
	head := make([]byte, headerLen)
	if _, err = io.ReadFull(r, head); err != nil {
		return 0, 0, nil, err
	}
	txID, length, unit, err := DecodeHeader(head)
	if err != nil {
		return 0, 0, nil, err
	}
	if length < 1 || length > 253 {
		return 0, 0, nil, fmt.Errorf("%w: longitud declarada %d", ErrShortFrame, length)
	}
	pdu = make([]byte, length-1) // la longitud incluye el unit id
	if _, err = io.ReadFull(r, pdu); err != nil {
		return 0, 0, nil, err
	}
	return txID, unit, pdu, nil
}
```

- [ ] **Step 4: Correr los tests y verificar que pasan**

Run: `go test ./internal/mbtcp/ -v`
Expected: PASS los cuatro

- [ ] **Step 5: Commit**

```bash
git add internal/mbtcp/frame.go internal/mbtcp/frame_test.go
git commit -m "Encuadre de frames Modbus TCP (MBAP + PDU)"
```

---

### Task 3: Cliente Modbus con distinción LinkDown / SlaveError

Esta es la tarea que arregla de raíz el bug que motivó esta reescritura. La distinción entre "se cayó el enlace" y "falló una variable" es lo que permite abortar el ciclo y cerrar el socket en el primer caso, y seguir adelante en el segundo.

**Files:**
- Create: `internal/mbtcp/client.go`, `internal/mbtcp/testserver.go`
- Test: `internal/mbtcp/client_test.go`

**Interfaces:**
- Consumes: `EncodeRequest`, `ReadFrame` (Tarea 2)
- Produces:
  - `type Conn interface { Read(fc byte, unit byte, addr, count uint16) ([]byte, error); Close() error }`
  - `func Dial(addr string, timeout time.Duration) (Conn, error)`
  - `type SlaveError struct { Function, Code byte }` con `Error() string`
  - `var ErrLinkDown = errors.New(...)`
  - `func IsLinkDown(err error) bool`
  - Equipo falso: `type TestServer struct{ ... }`, `func NewTestServer(t *testing.T, h Handler) *TestServer`, con `Addr() string`, `Close()`, `Drop()` (corta las conexiones vivas), `SetHandler(Handler)`

- [ ] **Step 1: Escribir los tests que fallan**

`internal/mbtcp/client_test.go`:
```go
package mbtcp

import (
	"errors"
	"testing"
	"time"
)

// fixedResponse devuelve siempre los mismos registros.
func fixedResponse(regs ...uint16) Handler {
	return func(fc, unit byte, addr, count uint16) ([]byte, *SlaveError) {
		out := make([]byte, 0, len(regs)*2)
		for _, r := range regs {
			out = append(out, byte(r>>8), byte(r))
		}
		return out, nil
	}
}

func TestReadHoldingRegisters(t *testing.T) {
	srv := NewTestServer(t, fixedResponse(0x1234, 0x5678))
	defer srv.Close()

	c, err := Dial(srv.Addr(), time.Second)
	if err != nil {
		t.Fatalf("no conecta: %v", err)
	}
	defer c.Close()

	data, err := c.Read(3, 1, 0, 2)
	if err != nil {
		t.Fatalf("error de lectura: %v", err)
	}
	if len(data) != 4 || data[0] != 0x12 || data[3] != 0x78 {
		t.Fatalf("datos incorrectos: % x", data)
	}
}

func TestModbusExceptionIsSlaveError(t *testing.T) {
	srv := NewTestServer(t, func(fc, unit byte, addr, count uint16) ([]byte, *SlaveError) {
		return nil, &SlaveError{Function: fc, Code: 2} // Illegal Data Address
	})
	defer srv.Close()

	c, _ := Dial(srv.Addr(), time.Second)
	defer c.Close()

	_, err := c.Read(3, 1, 0, 1)
	var se *SlaveError
	if !errors.As(err, &se) {
		t.Fatalf("se esperaba SlaveError, hubo: %v", err)
	}
	if se.Code != 2 {
		t.Fatalf("codigo de excepcion incorrecto: %d", se.Code)
	}
	if IsLinkDown(err) {
		t.Fatal("una excepcion Modbus NO es caida de enlace: el equipo contesto")
	}
}

func TestClosedSocketIsLinkDown(t *testing.T) {
	srv := NewTestServer(t, fixedResponse(1))
	defer srv.Close()

	c, _ := Dial(srv.Addr(), time.Second)
	defer c.Close()

	if _, err := c.Read(3, 1, 0, 1); err != nil {
		t.Fatalf("la primera lectura tenia que andar: %v", err)
	}
	srv.Drop() // se cae el enlace, como un cable desenchufado

	_, err := c.Read(3, 1, 0, 1)
	if !IsLinkDown(err) {
		t.Fatalf("se esperaba caida de enlace, hubo: %v", err)
	}
}

func TestTimeoutIsLinkDown(t *testing.T) {
	srv := NewTestServer(t, func(fc, unit byte, addr, count uint16) ([]byte, *SlaveError) {
		time.Sleep(300 * time.Millisecond) // mas lento que el timeout del cliente
		return []byte{0, 1}, nil
	})
	defer srv.Close()

	c, _ := Dial(srv.Addr(), 50*time.Millisecond)
	defer c.Close()

	if _, err := c.Read(3, 1, 0, 1); !IsLinkDown(err) {
		t.Fatalf("un timeout es caida de enlace, hubo: %v", err)
	}
}
```

- [ ] **Step 2: Correr los tests y verificar que fallan**

Run: `go test ./internal/mbtcp/ -run 'TestRead|TestModbusException|TestClosedSocket|TestTimeout'`
Expected: FAIL, `undefined: NewTestServer`

- [ ] **Step 3: Implementar el equipo falso**

`internal/mbtcp/testserver.go`:
```go
package mbtcp

import (
	"net"
	"sync"
	"testing"
)

// Handler responde una peticion de lectura del equipo falso. Devuelve los bytes
// de datos (sin cabecera ni byte count) o una excepcion Modbus.
type Handler func(fc, unit byte, addr, count uint16) ([]byte, *SlaveError)

// TestServer es un equipo Modbus falso. Existe para no estresar nunca equipos
// reales: toda la logica de fallas se prueba contra esto.
type TestServer struct {
	ln    net.Listener
	mu    sync.Mutex
	h     Handler
	conns []net.Conn
}

func NewTestServer(t *testing.T, h Handler) *TestServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("no se pudo levantar el equipo falso: %v", err)
	}
	s := &TestServer{ln: ln, h: h}
	go s.accept()
	return s
}

func (s *TestServer) Addr() string { return s.ln.Addr().String() }

func (s *TestServer) SetHandler(h Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.h = h
}

// Drop corta todas las conexiones vivas sin cerrar el listener: simula que se
// cae el enlace pero el equipo sigue existiendo.
func (s *TestServer) Drop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns {
		c.Close()
	}
	s.conns = nil
}

func (s *TestServer) Close() {
	s.Drop()
	s.ln.Close()
}

func (s *TestServer) accept() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns = append(s.conns, conn)
		s.mu.Unlock()
		go s.serve(conn)
	}
}

func (s *TestServer) serve(conn net.Conn) {
	defer conn.Close()
	for {
		txID, unit, pdu, err := ReadFrame(conn)
		if err != nil || len(pdu) < 5 {
			return
		}
		fc := pdu[0]
		addr := uint16(pdu[1])<<8 | uint16(pdu[2])
		count := uint16(pdu[3])<<8 | uint16(pdu[4])

		s.mu.Lock()
		h := s.h
		s.mu.Unlock()

		data, se := h(fc, unit, addr, count)
		var resp []byte
		if se != nil {
			resp = []byte{fc | 0x80, se.Code}
		} else {
			resp = append([]byte{fc, byte(len(data))}, data...)
		}
		if _, err := conn.Write(EncodeRequest(txID, unit, resp)); err != nil {
			return
		}
	}
}
```

- [ ] **Step 4: Implementar el cliente**

`internal/mbtcp/client.go`:
```go
package mbtcp

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// ErrLinkDown senala que se cayo el enlace con el equipo: timeout, socket
// cerrado o respuesta ininteligible. Es distinto de SlaveError, donde el equipo
// contesto correctamente que no puede servir esa lectura.
//
// La distincion no es cosmetica: ante LinkDown hay que abortar el ciclo y
// cerrar el socket a mano (el gotcha que motivo esta reescritura), ante
// SlaveError el ciclo sigue.
var ErrLinkDown = errors.New("enlace caido con el equipo")

// SlaveError es una excepcion Modbus devuelta por el equipo.
type SlaveError struct {
	Function byte
	Code     byte
}

func (e *SlaveError) Error() string {
	return fmt.Sprintf("excepcion Modbus %d (%s) en la funcion %d", e.Code, excName(e.Code), e.Function)
}

func excName(code byte) string {
	switch code {
	case 1:
		return "funcion ilegal"
	case 2:
		return "direccion ilegal"
	case 3:
		return "valor ilegal"
	case 4:
		return "fallo del esclavo"
	case 6:
		return "esclavo ocupado"
	case 10:
		return "gateway sin ruta"
	case 11:
		return "el equipo destino no respondio"
	default:
		return "desconocida"
	}
}

func IsLinkDown(err error) bool { return errors.Is(err, ErrLinkDown) }

// Conn es una conexion de solo lectura a un equipo Modbus.
type Conn interface {
	Read(fc, unit byte, addr, count uint16) ([]byte, error)
	Close() error
}

type client struct {
	mu      sync.Mutex
	conn    net.Conn
	timeout time.Duration
	txID    uint16
}

// Dial abre una conexion. El timeout aplica tanto al connect como a cada lectura.
func Dial(addr string, timeout time.Duration) (Conn, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrLinkDown, err)
	}
	return &client{conn: conn, timeout: timeout}, nil
}

func (c *client) Read(fc, unit byte, addr, count uint16) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.txID++
	pdu := []byte{fc, byte(addr >> 8), byte(addr), byte(count >> 8), byte(count)}

	// Deadline explicito en cada operacion: nunca una lectura puede quedar
	// colgada para siempre sobre un socket muerto.
	if err := c.conn.SetDeadline(time.Now().Add(c.timeout)); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrLinkDown, err)
	}
	if _, err := c.conn.Write(EncodeRequest(c.txID, unit, pdu)); err != nil {
		return nil, fmt.Errorf("%w: escribiendo: %v", ErrLinkDown, err)
	}
	_, _, resp, err := ReadFrame(c.conn)
	if err != nil {
		return nil, fmt.Errorf("%w: leyendo: %v", ErrLinkDown, err)
	}
	if len(resp) < 2 {
		return nil, fmt.Errorf("%w: respuesta corta", ErrLinkDown)
	}
	if resp[0]&0x80 != 0 {
		return nil, &SlaveError{Function: resp[0] &^ 0x80, Code: resp[1]}
	}
	byteCount := int(resp[1])
	if len(resp) < 2+byteCount {
		return nil, fmt.Errorf("%w: faltan datos (declara %d, hay %d)", ErrLinkDown, byteCount, len(resp)-2)
	}
	return resp[2 : 2+byteCount], nil
}

func (c *client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn.Close()
}
```

- [ ] **Step 5: Correr los tests y verificar que pasan**

Run: `go test ./internal/mbtcp/ -v`
Expected: PASS todos

- [ ] **Step 6: Commit**

```bash
git add internal/mbtcp/
git commit -m "Cliente Modbus TCP que distingue caida de enlace de excepcion del esclavo"
```

---

### Task 4: Decodificación de tipos y órdenes de bytes

**Files:**
- Create: `internal/device/types.go`
- Test: `internal/device/types_test.go`

**Interfaces:**
- Produces:
  - `type DataType string` con constantes `Int16`, `Uint16`, `Int32`, `Uint32`, `Float32`, `Bool`
  - `type ByteOrder string` con constantes `ABCD`, `CDAB`, `DCBA`
  - `func (t DataType) Registers() int`
  - `func Decode(t DataType, order ByteOrder, raw []byte, scale float64) (float64, error)`
  - `func EncodeFloat32(v float64) []uint16` (para publicar)

- [ ] **Step 1: Escribir los tests que fallan**

`internal/device/types_test.go`:
```go
package device

import (
	"math"
	"testing"
)

func TestDecodeFloat32ABCD(t *testing.T) {
	// 50.0 en IEEE-754 big-endian es 0x42480000.
	got, err := Decode(Float32, ABCD, []byte{0x42, 0x48, 0x00, 0x00}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got-50.0) > 1e-6 {
		t.Fatalf("se esperaba 50.0, hubo %v", got)
	}
}

func TestDecodeFloat32CDAB(t *testing.T) {
	// Mismo valor con las palabras invertidas.
	got, _ := Decode(Float32, CDAB, []byte{0x00, 0x00, 0x42, 0x48}, 1)
	if math.Abs(got-50.0) > 1e-6 {
		t.Fatalf("se esperaba 50.0, hubo %v", got)
	}
}

func TestDecodeInt16WithScale(t *testing.T) {
	// Un sensor entrega decimas de una unidad de ingenieria: 8000 * 0.1 = 800.0
	got, _ := Decode(Int16, ABCD, []byte{0x1F, 0x40}, 0.1)
	if math.Abs(got-800.0) > 1e-9 {
		t.Fatalf("se esperaba 800.0, hubo %v", got)
	}
}

func TestDecodeInt16Negative(t *testing.T) {
	// -500 centesimas de grado = -5.00 C. Verifica el signo.
	got, _ := Decode(Int16, ABCD, []byte{0xFE, 0x0C}, 0.01)
	if math.Abs(got-(-5.0)) > 1e-9 {
		t.Fatalf("se esperaba -5.0, hubo %v", got)
	}
}

func TestDecodeBool(t *testing.T) {
	on, _ := Decode(Bool, ABCD, []byte{0x01}, 1)
	off, _ := Decode(Bool, ABCD, []byte{0x00}, 1)
	if on != 1 || off != 0 {
		t.Fatalf("bool mal decodificado: %v / %v", on, off)
	}
}

func TestDecodeWrongLength(t *testing.T) {
	if _, err := Decode(Float32, ABCD, []byte{0x42, 0x48}, 1); err == nil {
		t.Fatal("un float32 con 2 bytes tiene que dar error")
	}
}

func TestRegisters(t *testing.T) {
	cases := map[DataType]int{Int16: 1, Uint16: 1, Float32: 2, Int32: 2, Uint32: 2, Bool: 1}
	for typ, want := range cases {
		if got := typ.Registers(); got != want {
			t.Errorf("%s: se esperaban %d registros, hubo %d", typ, want, got)
		}
	}
}

func TestEncodeFloat32RoundTrip(t *testing.T) {
	regs := EncodeFloat32(123.456)
	raw := []byte{byte(regs[0] >> 8), byte(regs[0]), byte(regs[1] >> 8), byte(regs[1])}
	got, _ := Decode(Float32, ABCD, raw, 1)
	if math.Abs(got-123.456) > 1e-3 {
		t.Fatalf("ida y vuelta rota: %v", got)
	}
}
```

- [ ] **Step 2: Correr los tests y verificar que fallan**

Run: `go test ./internal/device/`
Expected: FAIL, `undefined: Decode`

- [ ] **Step 3: Implementar**

`internal/device/types.go`:
```go
// Package device modela equipos Modbus y la decodificacion de sus datos.
package device

import (
	"encoding/binary"
	"fmt"
	"math"
)

type DataType string

const (
	Int16   DataType = "int16"
	Uint16  DataType = "uint16"
	Int32   DataType = "int32"
	Uint32  DataType = "uint32"
	Float32 DataType = "float32"
	Bool    DataType = "bool"
)

// ByteOrder describe el orden de palabras y bytes de los valores de 32 bits.
// ABCD es big-endian con la palabra alta primero, que es la convencion mas
// comun entre equipos de campo.
type ByteOrder string

const (
	ABCD ByteOrder = "ABCD"
	CDAB ByteOrder = "CDAB"
	DCBA ByteOrder = "DCBA"
)

// Registers dice cuantos registros Modbus ocupa el tipo.
func (t DataType) Registers() int {
	switch t {
	case Int32, Uint32, Float32:
		return 2
	default:
		return 1
	}
}

// reorder deja los 4 bytes en orden ABCD.
func reorder(order ByteOrder, b []byte) []byte {
	switch order {
	case CDAB:
		return []byte{b[2], b[3], b[0], b[1]}
	case DCBA:
		return []byte{b[3], b[2], b[1], b[0]}
	default:
		return b
	}
}

// Decode interpreta los bytes crudos como el tipo indicado y aplica la escala.
// Todo sale como float64: el mapa unificado publica siempre Float32 escalado,
// asi el SCADA no tiene que saber de escalas.
func Decode(t DataType, order ByteOrder, raw []byte, scale float64) (float64, error) {
	if scale == 0 {
		scale = 1
	}
	switch t {
	case Bool:
		if len(raw) < 1 {
			return 0, fmt.Errorf("bool: hacen falta 1 byte, hay %d", len(raw))
		}
		if raw[0] != 0 {
			return 1, nil
		}
		return 0, nil
	case Int16, Uint16:
		if len(raw) < 2 {
			return 0, fmt.Errorf("%s: hacen falta 2 bytes, hay %d", t, len(raw))
		}
		u := binary.BigEndian.Uint16(raw)
		if t == Int16 {
			return float64(int16(u)) * scale, nil
		}
		return float64(u) * scale, nil
	case Int32, Uint32, Float32:
		if len(raw) < 4 {
			return 0, fmt.Errorf("%s: hacen falta 4 bytes, hay %d", t, len(raw))
		}
		b := reorder(order, raw[:4])
		u := binary.BigEndian.Uint32(b)
		switch t {
		case Float32:
			return float64(math.Float32frombits(u)) * scale, nil
		case Int32:
			return float64(int32(u)) * scale, nil
		default:
			return float64(u) * scale, nil
		}
	}
	return 0, fmt.Errorf("tipo de dato desconocido: %q", t)
}

// EncodeFloat32 convierte un valor a los 2 registros big-endian que se publican.
func EncodeFloat32(v float64) []uint16 {
	bits := math.Float32bits(float32(v))
	return []uint16{uint16(bits >> 16), uint16(bits & 0xFFFF)}
}
```

- [ ] **Step 4: Correr los tests y verificar que pasan**

Run: `go test ./internal/device/ -v`
Expected: PASS todos

- [ ] **Step 5: Commit**

```bash
git add internal/device/
git commit -m "Decodificacion de tipos Modbus con ordenes de bytes y escalas"
```

---

### Task 5: Modelo de equipo y agrupación en bloques

Agrupar variables contiguas en una sola lectura minimiza la carga Modbus: es una política explícita en instalaciones industriales, no una optimización prematura.

**Files:**
- Create: `internal/device/device.go`, `internal/device/blocks.go`
- Test: `internal/device/blocks_test.go`

**Interfaces:**
- Consumes: `DataType`, `ByteOrder` (Tarea 4)
- Produces:
  - `type Variable struct { Name string; Unit byte; FC byte; Addr uint16; Type DataType; Order ByteOrder; Scale float64; Units string; Witness *Range }`
  - `type Range struct { Min, Max float64 }`
  - `type Device struct { Name, Description string; Conn ConnConfig; Poll PollConfig; Publish PublishConfig; ProtocolOffset int; Variables []Variable }`
  - `type Block struct { Unit, FC byte; Addr uint16; Count uint16; Vars []int }` — `Vars` son índices en `Device.Variables`
  - `func GroupBlocks(vars []Variable, offset int, maxRegs uint16) []Block`

- [ ] **Step 1: Escribir el test que falla**

`internal/device/blocks_test.go`:
```go
package device

import "testing"

func TestGroupBlocksContiguous(t *testing.T) {
	// Tres floats pegados en el mismo esclavo: una sola lectura de 6 registros.
	vars := []Variable{
		{Name: "a", Unit: 34, FC: 3, Addr: 2, Type: Float32},
		{Name: "b", Unit: 34, FC: 3, Addr: 4, Type: Float32},
		{Name: "c", Unit: 34, FC: 3, Addr: 6, Type: Float32},
	}
	blocks := GroupBlocks(vars, 0, 125)
	if len(blocks) != 1 {
		t.Fatalf("se esperaba 1 bloque, hubo %d", len(blocks))
	}
	if blocks[0].Addr != 2 || blocks[0].Count != 6 {
		t.Fatalf("bloque incorrecto: addr=%d count=%d", blocks[0].Addr, blocks[0].Count)
	}
	if len(blocks[0].Vars) != 3 {
		t.Fatalf("se esperaban 3 variables en el bloque, hubo %d", len(blocks[0].Vars))
	}
}

func TestGroupBlocksSplitsBySlave(t *testing.T) {
	vars := []Variable{
		{Name: "a", Unit: 29, FC: 3, Addr: 0, Type: Int16},
		{Name: "b", Unit: 30, FC: 3, Addr: 0, Type: Int16},
	}
	if got := len(GroupBlocks(vars, 0, 125)); got != 2 {
		t.Fatalf("distinto esclavo tiene que dar bloques distintos, hubo %d", got)
	}
}

func TestGroupBlocksSplitsByFunction(t *testing.T) {
	vars := []Variable{
		{Name: "a", Unit: 1, FC: 3, Addr: 0, Type: Uint16},
		{Name: "b", Unit: 1, FC: 1, Addr: 0, Type: Bool},
	}
	if got := len(GroupBlocks(vars, 0, 125)); got != 2 {
		t.Fatalf("distinta funcion tiene que dar bloques distintos, hubo %d", got)
	}
}

func TestGroupBlocksCutsOnGap(t *testing.T) {
	// Un hueco grande no se salva: leer 500 registros para aprovechar dos
	// variables seria peor que hacer dos lecturas.
	vars := []Variable{
		{Name: "a", Unit: 1, FC: 3, Addr: 0, Type: Uint16},
		{Name: "b", Unit: 1, FC: 3, Addr: 516, Type: Float32},
	}
	if got := len(GroupBlocks(vars, 0, 125)); got != 2 {
		t.Fatalf("un hueco de 516 registros tiene que cortar el bloque, hubo %d", got)
	}
}

func TestGroupBlocksRespectsMax(t *testing.T) {
	// 100 floats seguidos = 200 registros: no entran en una lectura de 125.
	var vars []Variable
	for i := 0; i < 100; i++ {
		vars = append(vars, Variable{Name: "v", Unit: 1, FC: 3, Addr: uint16(i * 2), Type: Float32})
	}
	blocks := GroupBlocks(vars, 0, 125)
	if len(blocks) < 2 {
		t.Fatalf("se esperaba mas de un bloque, hubo %d", len(blocks))
	}
	for _, b := range blocks {
		if b.Count > 125 {
			t.Fatalf("bloque de %d registros, excede el maximo", b.Count)
		}
	}
}

func TestGroupBlocksAppliesOffset(t *testing.T) {
	// Convencion de fabricante: direcciones 40000+, offset -40000.
	vars := []Variable{{Name: "f", Unit: 1, FC: 3, Addr: 40048, Type: Float32}}
	blocks := GroupBlocks(vars, -40000, 125)
	if blocks[0].Addr != 48 {
		t.Fatalf("el offset no se aplico: addr=%d", blocks[0].Addr)
	}
}
```

- [ ] **Step 2: Correr los tests y verificar que fallan**

Run: `go test ./internal/device/ -run TestGroup`
Expected: FAIL, `undefined: GroupBlocks`

- [ ] **Step 3: Implementar el modelo**

`internal/device/device.go`:
```go
package device

import (
	"net"
	"strconv"
	"time"
)

// Range es el rango plausible de una variable testigo.
type Range struct {
	Min float64
	Max float64
}

// Variable es una medida a leer de un equipo.
type Variable struct {
	Name    string
	Unit    byte   // esclavo Modbus; si es 0 se usa el del equipo
	FC      byte   // 1 (coils), 3 (holding) o 4 (input)
	Addr    uint16 // direccion tal como la da el fabricante
	Type    DataType
	Order   ByteOrder
	Scale   float64
	Units   string
	Witness *Range // si esta, la primera lectura tiene que caer adentro
}

type ConnConfig struct {
	Host              string
	Port              int
	Timeout           time.Duration
	Retries           int
	MaxConnsPerMinute int
	BackoffInitial    time.Duration
	BackoffMax        time.Duration
}

type PollConfig struct {
	Interval time.Duration
	Grace    time.Duration
	Watchdog time.Duration
}

// PublishMode es como se reasignan las direcciones al publicar.
type PublishMode string

const (
	// Compact reasigna todo contiguo desde Base, en el orden de la lista.
	Compact PublishMode = "compacto"
	// Mirror conserva la direccion original del equipo.
	Mirror PublishMode = "espejo"
)

type PublishConfig struct {
	Unit byte
	Mode PublishMode
	Base uint16
	Diag uint16
}

type Device struct {
	Name           string
	Description    string
	Conn           ConnConfig
	Poll           PollConfig
	Publish        PublishConfig
	ProtocolOffset int
	Variables      []Variable
}

// Addr devuelve la direccion de red del equipo.
func (d *Device) Addr() string {
	return net.JoinHostPort(d.Conn.Host, strconv.Itoa(d.Conn.Port))
}
```

- [ ] **Step 4: Implementar la agrupación**

`internal/device/blocks.go`:
```go
package device

import "sort"

// maxGap es el hueco maximo que se tolera dentro de un bloque. Leer algunos
// registros de mas sale mas barato que una transaccion extra; un hueco grande no.
const maxGap = 8

// Block es una lectura en bloque: una sola transaccion Modbus que trae varias
// variables contiguas. Minimizar la carga Modbus es politica explicita en
// instalaciones industriales, no una optimizacion prematura.
type Block struct {
	Unit  byte
	FC    byte
	Addr  uint16 // direccion de protocolo, con el offset ya aplicado
	Count uint16
	Vars  []int // indices en el slice original de variables
}

type keyed struct {
	idx  int
	unit byte
	fc   byte
	addr int
	regs int
}

// GroupBlocks agrupa las variables en la menor cantidad de lecturas posible.
// Corta al cambiar de esclavo o de funcion, ante un hueco mayor a maxGap, o al
// pasarse de maxRegs registros.
func GroupBlocks(vars []Variable, offset int, maxRegs uint16) []Block {
	if len(vars) == 0 {
		return nil
	}
	items := make([]keyed, 0, len(vars))
	for i, v := range vars {
		items = append(items, keyed{
			idx: i, unit: v.Unit, fc: v.FC,
			addr: int(v.Addr) + offset,
			regs: v.Type.Registers(),
		})
	}
	sort.Slice(items, func(a, b int) bool {
		if items[a].unit != items[b].unit {
			return items[a].unit < items[b].unit
		}
		if items[a].fc != items[b].fc {
			return items[a].fc < items[b].fc
		}
		return items[a].addr < items[b].addr
	})

	var blocks []Block
	var cur *Block
	var curEnd int

	flush := func() {
		if cur != nil {
			blocks = append(blocks, *cur)
			cur = nil
		}
	}
	for _, it := range items {
		end := it.addr + it.regs
		if cur != nil &&
			cur.Unit == it.unit && cur.FC == it.fc &&
			it.addr-curEnd <= maxGap &&
			end-int(cur.Addr) <= int(maxRegs) {
			cur.Vars = append(cur.Vars, it.idx)
			if end > curEnd {
				curEnd = end
				cur.Count = uint16(end - int(cur.Addr))
			}
			continue
		}
		flush()
		cur = &Block{Unit: it.unit, FC: it.fc, Addr: uint16(it.addr), Count: uint16(it.regs), Vars: []int{it.idx}}
		curEnd = end
	}
	flush()
	return blocks
}
```

- [ ] **Step 5: Correr los tests y verificar que pasan**

Run: `go test ./internal/device/ -v`
Expected: PASS todos

- [ ] **Step 6: Commit**

```bash
git add internal/device/
git commit -m "Modelo de equipo y agrupacion de variables en lecturas en bloque"
```

---

### Task 6: Parseo del YAML

**Files:**
- Create: `internal/config/config.go`
- Test: `internal/config/config_test.go`, `internal/config/testdata/ejemplo-min.yaml`

**Interfaces:**
- Consumes: `device.Device` (Tarea 5)
- Produces:
  - `func LoadDevice(path string) (*device.Device, error)`
  - `func LoadDir(dir string) ([]*device.Device, error)`

- [ ] **Step 1: Agregar la dependencia**

```bash
go get gopkg.in/yaml.v3
```

- [ ] **Step 2: Escribir el fixture y el test que falla**

`internal/config/testdata/ejemplo-min.yaml`:
```yaml
equipo:
  nombre: EJEMPLO
  descripcion: Equipo de prueba minimo

conexion:
  host: 192.0.2.10
  puerto: 502
  timeout: 2s
  reintentos: 0

poleo:
  intervalo: 1s
  gracia: 5s
  watchdog: 60s

publicar:
  unit: 1
  modo: compacto
  base: 0
  diagnostico: 30

variables:
  - {nombre: TempExterior, unit: 10, fc: 3, addr: 1,   tipo: int16,   escala: 0.01, unidad: C}
  - {nombre: Irradiancia,  unit: 11, fc: 3, addr: 100, tipo: float32, orden: ABCD,  unidad: W/m2}
  - {nombre: Frecuencia,   unit: 12, fc: 3, addr: 48,  tipo: float32, orden: ABCD,  unidad: Hz,
     testigo: {min: 45, max: 55}}
```

`internal/config/config_test.go`:
```go
package config

import (
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

func TestLoadDevice(t *testing.T) {
	d, err := LoadDevice("testdata/ejemplo-min.yaml")
	if err != nil {
		t.Fatalf("error cargando: %v", err)
	}
	if d.Name != "EJEMPLO" {
		t.Fatalf("nombre incorrecto: %q", d.Name)
	}
	if d.Conn.Host != "192.0.2.10" || d.Conn.Port != 502 {
		t.Fatalf("conexion incorrecta: %s:%d", d.Conn.Host, d.Conn.Port)
	}
	if d.Poll.Interval != time.Second || d.Poll.Grace != 5*time.Second {
		t.Fatalf("poleo incorrecto: %v / %v", d.Poll.Interval, d.Poll.Grace)
	}
	if d.Publish.Mode != device.Compact || d.Publish.Diag != 30 {
		t.Fatalf("publicacion incorrecta: %v / %d", d.Publish.Mode, d.Publish.Diag)
	}
	if len(d.Variables) != 3 {
		t.Fatalf("se esperaban 3 variables, hubo %d", len(d.Variables))
	}
}

func TestLoadDeviceDefaults(t *testing.T) {
	d, _ := LoadDevice("testdata/ejemplo-min.yaml")
	v := d.Variables[0]
	if v.Order != device.ABCD {
		t.Errorf("el orden por defecto tiene que ser ABCD, es %q", v.Order)
	}
	if d.Variables[1].Scale != 1 {
		t.Errorf("la escala por defecto tiene que ser 1, es %v", d.Variables[1].Scale)
	}
}

func TestLoadDeviceWitness(t *testing.T) {
	d, _ := LoadDevice("testdata/ejemplo-min.yaml")
	w := d.Variables[2].Witness
	if w == nil {
		t.Fatal("la variable testigo no se cargo")
	}
	if w.Min != 45 || w.Max != 55 {
		t.Fatalf("rango del testigo incorrecto: %v-%v", w.Min, w.Max)
	}
}

func TestLoadDeviceMissingFile(t *testing.T) {
	if _, err := LoadDevice("testdata/no-existe.yaml"); err == nil {
		t.Fatal("un archivo inexistente tiene que dar error")
	}
}
```

- [ ] **Step 3: Correr los tests y verificar que fallan**

Run: `go test ./internal/config/`
Expected: FAIL, `undefined: LoadDevice`

- [ ] **Step 4: Implementar**

`internal/config/config.go`:
```go
// Package config carga y valida las definiciones de equipo en YAML.
package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

// Los tipos yaml* son la forma en disco. Se traducen al modelo de device para
// que el resto del programa no dependa del formato del archivo. Las claves
// del YAML quedan en castellano (es el idioma del proyecto); los campos Go
// que las reciben, en ingles.
type yamlFile struct {
	Equipment struct {
		Name        string `yaml:"nombre"`
		Description string `yaml:"descripcion"`
	} `yaml:"equipo"`
	Connection struct {
		Host              string        `yaml:"host"`
		Port              int           `yaml:"puerto"`
		Timeout           time.Duration `yaml:"timeout"`
		Retries           int           `yaml:"reintentos"`
		MaxConnsPerMinute int           `yaml:"conexiones_por_minuto_max"`
		Backoff           struct {
			Initial time.Duration `yaml:"inicial"`
			Max     time.Duration `yaml:"maximo"`
		} `yaml:"backoff"`
	} `yaml:"conexion"`
	Polling struct {
		Interval time.Duration `yaml:"intervalo"`
		Grace    time.Duration `yaml:"gracia"`
		Watchdog time.Duration `yaml:"watchdog"`
	} `yaml:"poleo"`
	Reading struct {
		ProtocolOffset int `yaml:"offset_protocolo"`
	} `yaml:"lectura"`
	Publish struct {
		Unit byte   `yaml:"unit"`
		Mode string `yaml:"modo"`
		Base uint16 `yaml:"base"`
		Diag uint16 `yaml:"diagnostico"`
	} `yaml:"publicar"`
	Variables []yamlVar `yaml:"variables"`
}

type yamlVar struct {
	Name    string  `yaml:"nombre"`
	Unit    byte    `yaml:"unit"`
	FC      byte    `yaml:"fc"`
	Addr    uint16  `yaml:"addr"`
	Type    string  `yaml:"tipo"`
	Order   string  `yaml:"orden"`
	Scale   float64 `yaml:"escala"`
	Units   string  `yaml:"unidad"`
	Witness *struct {
		Min float64 `yaml:"min"`
		Max float64 `yaml:"max"`
	} `yaml:"testigo"`
}

// LoadDevice lee un YAML de equipo y lo valida.
func LoadDevice(path string) (*device.Device, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("leyendo %s: %w", path, err)
	}
	var f yamlFile
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true) // un campo mal escrito es un error, no un silencio
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("interpretando %s: %w", path, err)
	}

	d := &device.Device{
		Name:           f.Equipment.Name,
		Description:    f.Equipment.Description,
		ProtocolOffset: f.Reading.ProtocolOffset,
		Conn: device.ConnConfig{
			Host:              f.Connection.Host,
			Port:              f.Connection.Port,
			Timeout:           orDuration(f.Connection.Timeout, 2*time.Second),
			Retries:           f.Connection.Retries,
			MaxConnsPerMinute: f.Connection.MaxConnsPerMinute,
			BackoffInitial:    orDuration(f.Connection.Backoff.Initial, time.Second),
			BackoffMax:        orDuration(f.Connection.Backoff.Max, time.Minute),
		},
		Poll: device.PollConfig{
			Interval: orDuration(f.Polling.Interval, time.Second),
			Grace:    f.Polling.Grace,
			Watchdog: orDuration(f.Polling.Watchdog, time.Minute),
		},
		Publish: device.PublishConfig{
			Unit: f.Publish.Unit,
			Mode: device.PublishMode(orString(f.Publish.Mode, string(device.Compact))),
			Base: f.Publish.Base,
			Diag: f.Publish.Diag,
		},
	}
	for _, v := range f.Variables {
		nv := device.Variable{
			Name:  v.Name,
			Unit:  v.Unit,
			FC:    v.FC,
			Addr:  v.Addr,
			Type:  device.DataType(v.Type),
			Order: device.ByteOrder(orString(v.Order, string(device.ABCD))),
			Scale: orFloat(v.Scale, 1),
			Units: v.Units,
		}
		if v.Witness != nil {
			nv.Witness = &device.Range{Min: v.Witness.Min, Max: v.Witness.Max}
		}
		d.Variables = append(d.Variables, nv)
	}
	if err := ValidateDevice(d); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return d, nil
}

// LoadDir carga todos los YAML de un directorio, en orden alfabetico, y valida
// el conjunto (choques de direcciones entre equipos que comparten unit).
func LoadDir(dir string) ([]*device.Device, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		return nil, fmt.Errorf("no hay definiciones de equipo en %s", dir)
	}
	var devs []*device.Device
	for _, p := range paths {
		d, err := LoadDevice(p)
		if err != nil {
			return nil, err
		}
		devs = append(devs, d)
	}
	if err := ValidateSet(devs); err != nil {
		return nil, err
	}
	return devs, nil
}

func orDuration(v, def time.Duration) time.Duration {
	if v == 0 {
		return def
	}
	return v
}
func orString(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
func orFloat(v, def float64) float64 {
	if v == 0 {
		return def
	}
	return v
}
```

- [ ] **Step 5: Correr los tests — van a fallar por `ValidateDevice`/`ValidateSet` sin definir**

Esto es esperado: la Tarea 7 las implementa. Para cerrar esta tarea, crear stubs temporales en `validate.go` que devuelvan `nil`, con un comentario `// implementadas en la tarea siguiente`.

Run: `go test ./internal/config/ -v`
Expected: PASS los cuatro tests

- [ ] **Step 6: Commit**

```bash
git add internal/config/ go.mod go.sum
git commit -m "Carga de definiciones de equipo desde YAML"
```

---

### Task 7: Validaciones de arranque

La contrapartida necesaria de haber elegido un unit ID compartido: el programa avisa en el arranque en vez de que se descubra por un valor raro en una pantalla.

**Files:**
- Create: `internal/config/validate.go` (reemplaza los stubs de la Tarea 6)
- Test: `internal/config/validate_test.go`

**Interfaces:**
- Produces:
  - `func ValidateDevice(d *device.Device) error`
  - `func ValidateSet(devs []*device.Device) error`
  - `func PublishedRange(d *device.Device) (lo, hi uint16)` — rango de holding registers que ocupa el equipo, incluido el diagnóstico

- [ ] **Step 1: Escribir los tests que fallan**

`internal/config/validate_test.go`:
```go
package config

import (
	"strings"
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

func validDevice(name string, unit byte, base, diag uint16) *device.Device {
	return &device.Device{
		Name:    name,
		Conn:    device.ConnConfig{Host: "192.0.2.1", Port: 502, Timeout: time.Second},
		Poll:    device.PollConfig{Interval: time.Second, Watchdog: time.Minute},
		Publish: device.PublishConfig{Unit: unit, Mode: device.Compact, Base: base, Diag: diag},
		Variables: []device.Variable{
			{Name: "a", FC: 3, Addr: 0, Type: device.Float32, Order: device.ABCD, Scale: 1},
		},
	}
}

func TestValidateDeviceOK(t *testing.T) {
	if err := ValidateDevice(validDevice("AMB", 1, 0, 30)); err != nil {
		t.Fatalf("un equipo valido no tiene que dar error: %v", err)
	}
}

func TestValidateRejectsWriteFunction(t *testing.T) {
	d := validDevice("AMB", 1, 0, 30)
	d.Variables[0].FC = 6 // write single register
	err := ValidateDevice(d)
	if err == nil || !strings.Contains(err.Error(), "escritura") {
		t.Fatalf("se esperaba rechazo de la funcion de escritura, hubo: %v", err)
	}
}

func TestValidateRejectsUnknownType(t *testing.T) {
	d := validDevice("AMB", 1, 0, 30)
	d.Variables[0].Type = "float64"
	if err := ValidateDevice(d); err == nil {
		t.Fatal("un tipo desconocido tiene que dar error")
	}
}

func TestValidateRejectsOverlappingDiagnostics(t *testing.T) {
	// Una variable float32 en base 0 ocupa 0-1; el diagnostico en 1 pisa.
	d := validDevice("AMB", 1, 0, 1)
	err := ValidateDevice(d)
	if err == nil || !strings.Contains(err.Error(), "diagn") {
		t.Fatalf("se esperaba deteccion de solapamiento, hubo: %v", err)
	}
}

func TestValidateSetDetectsCollisionBetweenDevices(t *testing.T) {
	// Dos equipos en el mismo unit con rangos que se pisan.
	a := validDevice("AMB", 1, 0, 30)
	b := validDevice("PROT", 1, 0, 40)
	err := ValidateSet([]*device.Device{a, b})
	if err == nil || !strings.Contains(err.Error(), "AMB") || !strings.Contains(err.Error(), "PROT") {
		t.Fatalf("se esperaba choque entre AMB y PROT, hubo: %v", err)
	}
}

func TestValidateSetAllowsSameUnitWithoutCollision(t *testing.T) {
	// Es el caso pedido: todo bajo el unit 1, con bases separadas.
	a := validDevice("AMB", 1, 0, 30)
	b := validDevice("PROT", 1, 100, 140)
	if err := ValidateSet([]*device.Device{a, b}); err != nil {
		t.Fatalf("compartir unit sin pisarse tiene que ser valido: %v", err)
	}
}

func TestValidateSetAllowsSameAddressesOnDifferentUnit(t *testing.T) {
	a := validDevice("AMB", 1, 0, 30)
	b := validDevice("PROT", 2, 0, 30)
	if err := ValidateSet([]*device.Device{a, b}); err != nil {
		t.Fatalf("unidades distintas no se pisan: %v", err)
	}
}

func TestValidateSetRejectsDuplicateNames(t *testing.T) {
	a := validDevice("AMB", 1, 0, 30)
	b := validDevice("AMB", 2, 0, 30)
	if err := ValidateSet([]*device.Device{a, b}); err == nil {
		t.Fatal("dos equipos con el mismo nombre tienen que dar error")
	}
}
```

- [ ] **Step 2: Correr los tests y verificar que fallan**

Run: `go test ./internal/config/ -run TestValidate`
Expected: FAIL (los stubs devuelven nil)

- [ ] **Step 3: Implementar**

`internal/config/validate.go`:
```go
package config

import (
	"fmt"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

// diagRegs es el tamano del bloque de diagnostico para n variables:
// epoch(2) + mascara(1) + ciclo(1) + fallas(1) + estado(1) + mascara extra.
func diagRegs(n int) uint16 {
	extra := 0
	if n > 16 {
		extra = (n - 1) / 16 // registros de mascara mas alla del primero
	}
	return uint16(6 + extra)
}

// PublishedRange devuelve el rango de holding registers que ocupa el equipo,
// incluido su bloque de diagnostico.
func PublishedRange(d *device.Device) (lo, hi uint16) {
	lo, hi = d.Publish.Diag, d.Publish.Diag+diagRegs(len(d.Variables))
	first := true
	for _, v := range d.Variables {
		if v.Type == device.Bool {
			continue // los bool viven en el espacio de coils, no de holding
		}
		var a uint16
		if d.Publish.Mode == device.Mirror {
			a = uint16(int(v.Addr) + d.ProtocolOffset)
		} else {
			a = d.Publish.Base + publishOffset(d, v.Name)
		}
		b := a + uint16(v.Type.Registers())
		if first {
			lo, hi = min16(lo, a), max16(hi, b)
			first = false
			continue
		}
		lo, hi = min16(lo, a), max16(hi, b)
	}
	return lo, hi
}

// publishOffset da el desplazamiento de una variable en modo compacto: las
// variables se publican contiguas, en el orden de la lista, todas como Float32.
func publishOffset(d *device.Device, name string) uint16 {
	var off uint16
	for _, v := range d.Variables {
		if v.Name == name {
			return off
		}
		if v.Type != device.Bool {
			off += 2 // todo se publica como Float32
		}
	}
	return off
}

func ValidateDevice(d *device.Device) error {
	if d.Name == "" {
		return fmt.Errorf("el equipo no tiene nombre")
	}
	if d.Conn.Host == "" || d.Conn.Port == 0 {
		return fmt.Errorf("%s: falta host o puerto", d.Name)
	}
	if d.Poll.Interval <= 0 {
		return fmt.Errorf("%s: el intervalo de poleo tiene que ser mayor a cero", d.Name)
	}
	if d.Publish.Mode != device.Compact && d.Publish.Mode != device.Mirror {
		return fmt.Errorf("%s: modo de publicacion desconocido %q", d.Name, d.Publish.Mode)
	}
	if len(d.Variables) == 0 {
		return fmt.Errorf("%s: no declara ninguna variable", d.Name)
	}
	seen := map[string]bool{}
	for _, v := range d.Variables {
		if v.Name == "" {
			return fmt.Errorf("%s: hay una variable sin nombre", d.Name)
		}
		if seen[v.Name] {
			return fmt.Errorf("%s: la variable %q esta repetida", d.Name, v.Name)
		}
		seen[v.Name] = true

		switch v.FC {
		case 1, 3, 4:
		case 5, 6, 15, 16:
			return fmt.Errorf("%s/%s: la funcion %d es de escritura y este programa "+
				"no escribe nunca (los coils de comando abren interruptores)", d.Name, v.Name, v.FC)
		default:
			return fmt.Errorf("%s/%s: funcion Modbus desconocida: %d", d.Name, v.Name, v.FC)
		}
		if v.Type.Registers() == 0 {
			return fmt.Errorf("%s/%s: tipo de dato desconocido: %q", d.Name, v.Name, v.Type)
		}
		switch v.Type {
		case device.Int16, device.Uint16, device.Int32, device.Uint32, device.Float32, device.Bool:
		default:
			return fmt.Errorf("%s/%s: tipo de dato desconocido: %q", d.Name, v.Name, v.Type)
		}
		switch v.Order {
		case device.ABCD, device.CDAB, device.DCBA:
		default:
			return fmt.Errorf("%s/%s: orden de bytes desconocido: %q", d.Name, v.Name, v.Order)
		}
		if v.Witness != nil && v.Witness.Min >= v.Witness.Max {
			return fmt.Errorf("%s/%s: rango del testigo invalido (%v-%v)",
				d.Name, v.Name, v.Witness.Min, v.Witness.Max)
		}
	}
	// El bloque de diagnostico no puede pisar variables publicadas.
	diagLo := d.Publish.Diag
	diagHi := diagLo + diagRegs(len(d.Variables))
	for _, v := range d.Variables {
		if v.Type == device.Bool {
			continue
		}
		var a uint16
		if d.Publish.Mode == device.Mirror {
			a = uint16(int(v.Addr) + d.ProtocolOffset)
		} else {
			a = d.Publish.Base + publishOffset(d, v.Name)
		}
		b := a + uint16(v.Type.Registers())
		if a < diagHi && diagLo < b {
			return fmt.Errorf("%s: el bloque de diagnostico (%d-%d) pisa a la variable %s (%d-%d)",
				d.Name, diagLo, diagHi-1, v.Name, a, b-1)
		}
	}
	return nil
}

// ValidateSet valida el conjunto: nombres unicos y sin choques de direcciones
// entre equipos que comparten unit ID.
func ValidateSet(devs []*device.Device) error {
	names := map[string]bool{}
	for _, d := range devs {
		if names[d.Name] {
			return fmt.Errorf("hay dos equipos con el nombre %q", d.Name)
		}
		names[d.Name] = true
	}
	for i := 0; i < len(devs); i++ {
		for j := i + 1; j < len(devs); j++ {
			a, b := devs[i], devs[j]
			if a.Publish.Unit != b.Publish.Unit {
				continue
			}
			aLo, aHi := PublishedRange(a)
			bLo, bHi := PublishedRange(b)
			if aLo < bHi && bLo < aHi {
				return fmt.Errorf("%s (%d-%d) y %s (%d-%d) se pisan en el unit %d: "+
					"cambia la base de alguno de los dos",
					a.Name, aLo, aHi-1, b.Name, bLo, bHi-1, a.Publish.Unit)
			}
		}
	}
	return nil
}

func min16(a, b uint16) uint16 {
	if a < b {
		return a
	}
	return b
}
func max16(a, b uint16) uint16 {
	if a > b {
		return a
	}
	return b
}
```

- [ ] **Step 4: Correr los tests y verificar que pasan**

Run: `go test ./internal/config/ -v`
Expected: PASS todos

- [ ] **Step 5: Commit**

```bash
git add internal/config/
git commit -m "Validaciones de arranque: choques de direcciones y rechazo de funciones de escritura"
```

---

### Task 8: Datastore unificado

**Files:**
- Create: `internal/store/store.go`
- Test: `internal/store/store_test.go`

**Interfaces:**
- Consumes: `device.Device`, `device.EncodeFloat32` (Tareas 4-5)
- Produces:
  - `type Status uint16` con `StatusOK=0`, `StatusPartial=1`, `StatusTotal=2`, `StatusUnreachable=3`
  - `type Snapshot struct { Values map[string]float64; Mask []uint16; Cycle uint16; Epoch int64; Status Status; Failed int }`
  - `type Store struct{ ... }`, `func New(devs []*device.Device) *Store`
  - `func (s *Store) Update(devName string, values map[string]float64, mask []uint16, cycle uint16, epoch int64, st Status)`
  - `func (s *Store) Snapshot(devName string) Snapshot`
  - `func (s *Store) ReadHolding(unit byte, addr, count uint16) ([]uint16, bool)`
  - `func (s *Store) ReadCoils(unit byte, addr, count uint16) ([]bool, bool)`

- [ ] **Step 1: Escribir los tests que fallan**

`internal/store/store_test.go`:
```go
package store

import (
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

// ambientDevice es el equipo de ejemplo chico: pocas variables, mezcla de
// enteros con escala y float32, varios esclavos internos, publicacion
// compacta.
func ambientDevice() *device.Device {
	d := &device.Device{
		Name:    "AMB",
		Conn:    device.ConnConfig{Host: "h", Port: 502, Timeout: time.Second},
		Poll:    device.PollConfig{Interval: time.Second},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Compact, Base: 0, Diag: 10},
	}
	names := []string{"TempExterior", "Humedad", "Irradiancia", "Presion", "VelocidadViento"}
	for _, n := range names {
		d.Variables = append(d.Variables, device.Variable{
			Name: n, FC: 3, Type: device.Float32, Order: device.ABCD, Scale: 1,
		})
	}
	return d
}

// El layout publicado es un contrato: si una direccion ya publicada se mueve,
// cualquier cliente que ya la este leyendo se rompe en silencio.
func TestCompactLayoutIsAContract(t *testing.T) {
	d := ambientDevice()
	s := New([]*device.Device{d})
	s.Update("AMB", map[string]float64{"Irradiancia": 812.5, "VelocidadViento": 4.25}, []uint16{0x1F}, 7, 1755000000, StatusOK)

	// Irradiancia es la tercera variable: addr 4.
	regs, ok := s.ReadHolding(1, 4, 2)
	if !ok {
		t.Fatal("no se pudo leer la direccion 4")
	}
	if got := decodeF32(regs); got != 812.5 {
		t.Fatalf("Irradiancia tiene que estar en la direccion 4, hubo %v", got)
	}
	// VelocidadViento es la quinta: addr 8.
	regs, _ = s.ReadHolding(1, 8, 2)
	if got := decodeF32(regs); got != 4.25 {
		t.Fatalf("VelocidadViento tiene que estar en la direccion 8, hubo %v", got)
	}
	// Diagnostico: epoch en 10-11, mascara en 12, ciclo en 13.
	regs, _ = s.ReadHolding(1, 10, 4)
	epoch := int64(regs[0])<<16 | int64(regs[1])
	if epoch != 1755000000 {
		t.Fatalf("el epoch tiene que estar en 10-11, hubo %d", epoch)
	}
	if regs[2] != 0x1F {
		t.Fatalf("la mascara tiene que estar en 12, hubo 0x%X", regs[2])
	}
	if regs[3] != 7 {
		t.Fatalf("el ciclo tiene que estar en 13, hubo %d", regs[3])
	}
}

func TestNewDiagnosticFields(t *testing.T) {
	s := New([]*device.Device{ambientDevice()})
	s.Update("AMB", nil, []uint16{0x1B}, 1, 1, StatusPartial)
	regs, _ := s.ReadHolding(1, 14, 2)
	if regs[0] != 1 {
		t.Fatalf("la cantidad de fallas va en 14, hubo %d", regs[0])
	}
	if Status(regs[1]) != StatusPartial {
		t.Fatalf("el estado va en 15, hubo %d", regs[1])
	}
}

func TestRetainedValues(t *testing.T) {
	s := New([]*device.Device{ambientDevice()})
	s.Update("AMB", map[string]float64{"TempExterior": 25.5}, []uint16{0x1F}, 1, 1, StatusOK)
	// Un ciclo con falla no manda TempExterior: se tiene que conservar el ultimo valor.
	s.Update("AMB", nil, []uint16{0x1E}, 2, 2, StatusPartial)
	regs, _ := s.ReadHolding(1, 0, 2) // TempExterior es la primera variable: addr 0
	if got := decodeF32(regs); got != 25.5 {
		t.Fatalf("se tenia que retener 25.5, hubo %v", got)
	}
}

func TestReadOutOfRange(t *testing.T) {
	s := New([]*device.Device{ambientDevice()})
	if _, ok := s.ReadHolding(9, 0, 2); ok {
		t.Fatal("un unit inexistente no puede devolver ok")
	}
	if _, ok := s.ReadHolding(1, 60000, 2); ok {
		t.Fatal("una direccion no mapeada no puede devolver ok")
	}
}

func TestCoilsInMirrorMode(t *testing.T) {
	d := &device.Device{
		Name:    "PROT",
		Conn:    device.ConnConfig{Host: "h", Port: 502},
		Poll:    device.PollConfig{Interval: time.Second},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Mirror, Diag: 41000},
		Variables: []device.Variable{
			{Name: "EstadoDisyuntor", FC: 1, Addr: 10, Type: device.Bool, Order: device.ABCD, Scale: 1},
		},
	}
	s := New([]*device.Device{d})
	s.Update("PROT", map[string]float64{"EstadoDisyuntor": 1}, []uint16{1}, 1, 1, StatusOK)
	bits, ok := s.ReadCoils(1, 10, 1)
	if !ok || !bits[0] {
		t.Fatalf("el coil tiene que publicarse en su direccion original: ok=%v bits=%v", ok, bits)
	}
}

func decodeF32(regs []uint16) float64 {
	v, _ := device.Decode(device.Float32, device.ABCD,
		[]byte{byte(regs[0] >> 8), byte(regs[0]), byte(regs[1] >> 8), byte(regs[1])}, 1)
	return v
}
```

- [ ] **Step 2: Correr los tests y verificar que fallan**

Run: `go test ./internal/store/`
Expected: FAIL, `undefined: New`

- [ ] **Step 3: Implementar**

`internal/store/store.go`:
```go
// Package store mantiene el mapa unificado en memoria que consumen el servidor
// Modbus, el HTTP y la historia.
package store

import (
	"sync"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

type Status uint16

const (
	StatusOK          Status = 0
	StatusPartial     Status = 1
	StatusTotal       Status = 2
	StatusUnreachable Status = 3
)

// Snapshot es una foto consistente del estado de un equipo.
type Snapshot struct {
	Device string
	Values map[string]float64
	Mask   []uint16
	Cycle  uint16
	Epoch  int64
	Status Status
	Failed int
}

type devState struct {
	dev *device.Device
	// holdingAddr da, por nombre de variable, la direccion publicada.
	holdingAddr map[string]uint16
	coilAddr    map[string]uint16
	values      map[string]float64
	mask        []uint16
	cycle       uint16
	epoch       int64
	status      Status
	failed      int
}

type Store struct {
	mu   sync.RWMutex
	devs map[string]*devState
	// holding[unit][addr] y coils[unit][addr]: mapas dispersos, porque en modo
	// espejo las direcciones pueden ser ralas (un equipo puede publicar recien
	// desde 40000+).
	holding map[byte]map[uint16]uint16
	coils   map[byte]map[uint16]bool
}

func New(devs []*device.Device) *Store {
	s := &Store{
		devs:    map[string]*devState{},
		holding: map[byte]map[uint16]uint16{},
		coils:   map[byte]map[uint16]bool{},
	}
	for _, d := range devs {
		st := &devState{
			dev:         d,
			holdingAddr: map[string]uint16{},
			coilAddr:    map[string]uint16{},
			values:      map[string]float64{},
			mask:        make([]uint16, maskRegs(len(d.Variables))),
		}
		var off uint16
		for _, v := range d.Variables {
			if v.Type == device.Bool {
				a := v.Addr
				if d.Publish.Mode == device.Mirror {
					a = uint16(int(v.Addr) + d.ProtocolOffset)
				}
				st.coilAddr[v.Name] = a
				s.ensureCoils(d.Publish.Unit)[a] = false
				continue
			}
			var a uint16
			if d.Publish.Mode == device.Mirror {
				a = uint16(int(v.Addr) + d.ProtocolOffset)
			} else {
				a = d.Publish.Base + off
				off += 2 // todo se publica como Float32
			}
			st.holdingAddr[v.Name] = a
			h := s.ensureHolding(d.Publish.Unit)
			h[a], h[a+1] = 0, 0
		}
		// Reservar el bloque de diagnostico.
		h := s.ensureHolding(d.Publish.Unit)
		for i := uint16(0); i < 6+uint16(len(st.mask))-1; i++ {
			h[d.Publish.Diag+i] = 0
		}
		s.devs[d.Name] = st
	}
	return s
}

func maskRegs(n int) int {
	if n <= 0 {
		return 1
	}
	return (n + 15) / 16
}

func (s *Store) ensureHolding(unit byte) map[uint16]uint16 {
	if s.holding[unit] == nil {
		s.holding[unit] = map[uint16]uint16{}
	}
	return s.holding[unit]
}

func (s *Store) ensureCoils(unit byte) map[uint16]bool {
	if s.coils[unit] == nil {
		s.coils[unit] = map[uint16]bool{}
	}
	return s.coils[unit]
}

// Update publica un ciclo completo de un equipo. Las variables ausentes en
// values conservan su ultimo valor bueno: nunca se publica 0 ni NaN ante falla,
// la validez se senala en la mascara.
func (s *Store) Update(devName string, values map[string]float64, mask []uint16,
	cycle uint16, epoch int64, st Status) {

	s.mu.Lock()
	defer s.mu.Unlock()
	ds := s.devs[devName]
	if ds == nil {
		return
	}
	h := s.ensureHolding(ds.dev.Publish.Unit)
	c := s.ensureCoils(ds.dev.Publish.Unit)

	for name, v := range values {
		ds.values[name] = v
		if a, ok := ds.holdingAddr[name]; ok {
			regs := device.EncodeFloat32(v)
			h[a], h[a+1] = regs[0], regs[1]
		}
		if a, ok := ds.coilAddr[name]; ok {
			c[a] = v != 0
		}
	}
	copy(ds.mask, mask)
	ds.cycle, ds.epoch, ds.status = cycle, epoch, st

	ds.failed = 0
	for i := range ds.dev.Variables {
		if i/16 < len(ds.mask) && ds.mask[i/16]&(1<<(i%16)) == 0 {
			ds.failed++
		}
	}

	// Bloque de diagnostico. El orden de los primeros cuatro registros es un
	// contrato: epoch(+0,+1), mascara(+2), ciclo(+3). Los campos nuevos crecen
	// hacia adelante para no mover nada de lo que ya este leyendo un cliente.
	d := ds.dev.Publish.Diag
	h[d] = uint16(epoch >> 16)
	h[d+1] = uint16(epoch & 0xFFFF)
	h[d+2] = ds.mask[0]
	h[d+3] = cycle
	h[d+4] = uint16(ds.failed)
	h[d+5] = uint16(st)
	for i := 1; i < len(ds.mask); i++ {
		h[d+5+uint16(i)] = ds.mask[i]
	}
}

func (s *Store) Snapshot(devName string) Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ds := s.devs[devName]
	if ds == nil {
		return Snapshot{Device: devName}
	}
	vals := make(map[string]float64, len(ds.values))
	for k, v := range ds.values {
		vals[k] = v
	}
	mask := append([]uint16(nil), ds.mask...)
	return Snapshot{
		Device: devName, Values: vals, Mask: mask, Cycle: ds.cycle,
		Epoch: ds.epoch, Status: ds.status, Failed: ds.failed,
	}
}

func (s *Store) Devices() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.devs))
	for n := range s.devs {
		out = append(out, n)
	}
	return out
}

// ReadHolding sirve al servidor Modbus. Devuelve false si alguna direccion del
// rango no esta mapeada, para que el servidor conteste excepcion 2.
func (s *Store) ReadHolding(unit byte, addr, count uint16) ([]uint16, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	h := s.holding[unit]
	if h == nil {
		return nil, false
	}
	out := make([]uint16, count)
	for i := uint16(0); i < count; i++ {
		v, ok := h[addr+i]
		if !ok {
			return nil, false
		}
		out[i] = v
	}
	return out, true
}

func (s *Store) ReadCoils(unit byte, addr, count uint16) ([]bool, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.coils[unit]
	if c == nil {
		return nil, false
	}
	out := make([]bool, count)
	for i := uint16(0); i < count; i++ {
		v, ok := c[addr+i]
		if !ok {
			return nil, false
		}
		out[i] = v
	}
	return out, true
}
```

- [ ] **Step 4: Correr los tests y verificar que pasan**

Run: `go test ./internal/store/ -v`
Expected: PASS todos, especialmente `TestCompactLayoutIsAContract`

- [ ] **Step 5: Commit**

```bash
git add internal/store/
git commit -m "Datastore unificado con layouts compacto y espejo"
```

---

### Task 9: Servidor Modbus de solo lectura

**Files:**
- Create: `internal/mbtcp/server.go`
- Test: `internal/mbtcp/server_test.go`

**Interfaces:**
- Consumes: `ReadFrame`, `EncodeRequest` (Tarea 2)
- Produces:
  - `type Source interface { ReadHolding(unit byte, addr, count uint16) ([]uint16, bool); ReadCoils(unit byte, addr, count uint16) ([]bool, bool) }`
  - `type Server struct{ ... }`, `func NewServer(src Source) *Server`
  - `func (s *Server) Serve(ln net.Listener) error`, `func (s *Server) Close() error`

- [ ] **Step 1: Escribir los tests que fallan**

`internal/mbtcp/server_test.go`:
```go
package mbtcp

import (
	"errors"
	"net"
	"testing"
	"time"
)

type fakeSource struct{}

func (fakeSource) ReadHolding(unit byte, addr, count uint16) ([]uint16, bool) {
	if unit != 1 || addr >= 100 {
		return nil, false
	}
	out := make([]uint16, count)
	for i := range out {
		out[i] = addr + uint16(i)
	}
	return out, true
}

func (fakeSource) ReadCoils(unit byte, addr, count uint16) ([]bool, bool) {
	if unit != 1 || addr >= 100 {
		return nil, false
	}
	out := make([]bool, count)
	for i := range out {
		out[i] = (addr+uint16(i))%2 == 0
	}
	return out, true
}

func startTestServer(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(fakeSource{})
	go srv.Serve(ln)
	return ln.Addr().String(), func() { srv.Close() }
}

func TestServerRespondsHolding(t *testing.T) {
	addr, stop := startTestServer(t)
	defer stop()

	c, _ := Dial(addr, time.Second)
	defer c.Close()

	data, err := c.Read(3, 1, 5, 2)
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if len(data) != 4 || data[1] != 5 || data[3] != 6 {
		t.Fatalf("datos incorrectos: % x", data)
	}
}

func TestServerUnmappedAddress(t *testing.T) {
	addr, stop := startTestServer(t)
	defer stop()

	c, _ := Dial(addr, time.Second)
	defer c.Close()

	_, err := c.Read(3, 1, 500, 1)
	var se *SlaveError
	if !errors.As(err, &se) || se.Code != 2 {
		t.Fatalf("se esperaba excepcion 2, hubo: %v", err)
	}
}

// El test que importa: el servidor NO puede escribir jamas.
func TestServerRejectsWrites(t *testing.T) {
	addr, stop := startTestServer(t)
	defer stop()

	c, _ := Dial(addr, time.Second)
	defer c.Close()

	for _, fc := range []byte{5, 6, 15, 16} {
		_, err := c.Read(fc, 1, 1, 1)
		var se *SlaveError
		if !errors.As(err, &se) || se.Code != 1 {
			t.Fatalf("la funcion de escritura %d tiene que dar excepcion 1, hubo: %v", fc, err)
		}
	}
}

func TestServerHandlesMultipleClients(t *testing.T) {
	addr, stop := startTestServer(t)
	defer stop()

	for i := 0; i < 3; i++ {
		c, err := Dial(addr, time.Second)
		if err != nil {
			t.Fatalf("cliente %d no conecta: %v", i, err)
		}
		if _, err := c.Read(3, 1, 0, 1); err != nil {
			t.Fatalf("cliente %d no lee: %v", i, err)
		}
		defer c.Close()
	}
}
```

- [ ] **Step 2: Correr los tests y verificar que fallan**

Run: `go test ./internal/mbtcp/ -run TestServer`
Expected: FAIL, `undefined: NewServer`

- [ ] **Step 3: Implementar**

`internal/mbtcp/server.go`:
```go
package mbtcp

import (
	"log/slog"
	"net"
	"sync"
)

// Source es el origen de datos del servidor. Devuelve false cuando el rango
// pedido no esta mapeado, y el servidor contesta excepcion 2.
type Source interface {
	ReadHolding(unit byte, addr, count uint16) ([]uint16, bool)
	ReadCoils(unit byte, addr, count uint16) ([]bool, bool)
}

// Server es un servidor Modbus TCP de SOLO LECTURA.
//
// No implementa ninguna funcion de escritura, y no es un olvido: en equipos
// reales suele haber coils cableados a comandos (apertura y cierre de
// interruptores, arranque de motores, entre otros). Con un servidor que no
// sabe escribir, un tag mal configurado en el SCADA no puede disparar un
// comando por construccion.
type Server struct {
	src    Source
	mu     sync.Mutex
	ln     net.Listener
	closed bool
}

func NewServer(src Source) *Server { return &Server{src: src} }

func (s *Server) Serve(ln net.Listener) error {
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()
	for {
		conn, err := ln.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return nil
			}
			return err
		}
		go s.handle(conn)
	}
}

func (s *Server) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.ln != nil {
		return s.ln.Close()
	}
	return nil
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	for {
		txID, unit, pdu, err := ReadFrame(conn)
		if err != nil {
			return
		}
		resp := s.respond(unit, pdu)
		if _, err := conn.Write(EncodeRequest(txID, unit, resp)); err != nil {
			return
		}
	}
}

func (s *Server) respond(unit byte, pdu []byte) []byte {
	if len(pdu) < 5 {
		return []byte{pdu[0] | 0x80, 3}
	}
	fc := pdu[0]
	addr := uint16(pdu[1])<<8 | uint16(pdu[2])
	count := uint16(pdu[3])<<8 | uint16(pdu[4])

	switch fc {
	case 3, 4:
		if count == 0 || count > 125 {
			return []byte{fc | 0x80, 3}
		}
		regs, ok := s.src.ReadHolding(unit, addr, count)
		if !ok {
			return []byte{fc | 0x80, 2}
		}
		out := make([]byte, 2+len(regs)*2)
		out[0], out[1] = fc, byte(len(regs)*2)
		for i, r := range regs {
			out[2+i*2] = byte(r >> 8)
			out[3+i*2] = byte(r)
		}
		return out
	case 1, 2:
		if count == 0 || count > 2000 {
			return []byte{fc | 0x80, 3}
		}
		bits, ok := s.src.ReadCoils(unit, addr, count)
		if !ok {
			return []byte{fc | 0x80, 2}
		}
		nbytes := (len(bits) + 7) / 8
		out := make([]byte, 2+nbytes)
		out[0], out[1] = fc, byte(nbytes)
		for i, b := range bits {
			if b {
				out[2+i/8] |= 1 << (i % 8)
			}
		}
		return out
	case 5, 6, 15, 16, 22, 23:
		// Que alguien intente escribir es senal de configuracion mal hecha:
		// hay que enterarse, no solo rechazarlo en silencio.
		slog.Warn("peticion de ESCRITURA rechazada",
			"funcion", fc, "unit", unit, "addr", addr,
			"detalle", "este gateway es de solo lectura por diseno")
		return []byte{fc | 0x80, 1}
	default:
		return []byte{fc | 0x80, 1}
	}
}
```

- [ ] **Step 4: Correr los tests y verificar que pasan**

Run: `go test ./internal/mbtcp/ -v`
Expected: PASS todos

- [ ] **Step 5: Commit**

```bash
git add internal/mbtcp/server.go internal/mbtcp/server_test.go
git commit -m "Servidor Modbus TCP de solo lectura, sin funciones de escritura"
```

---

### Task 10: Máquina de estados de cortes, gracia y microcortes

El corazón de la paridad de comportamiento con la versión Python que este proyecto reemplaza. No hace I/O: recibe la máscara cruda y el timestamp, devuelve la máscara efectiva y los eventos.

**Files:**
- Create: `internal/poller/state.go`
- Test: `internal/poller/state_test.go`

**Interfaces:**
- Produces:
  - `type Event struct { Kind EventKind; Start, End time.Time; Vars []string; Cycles int }`
  - `type EventKind string` con `OutageOpened`, `OutageUpdated`, `OutageClosed`, `Microcut`
  - `type Machine struct{ ... }`, `func NewMachine(names []string, grace time.Duration) *Machine`
  - `func (m *Machine) Step(ts time.Time, raw []uint16) (effective []uint16, events []Event)`
  - `func (m *Machine) Microcuts() int`

- [ ] **Step 1: Escribir los tests que fallan**

`internal/poller/state_test.go`:
```go
package poller

import (
	"testing"
	"time"
)

var varNames = []string{"a", "b", "c"}

func allGood() []uint16 { return []uint16{0b111} }
func failureMask(bits ...int) []uint16 {
	m := uint16(0b111)
	for _, b := range bits {
		m &^= 1 << b
	}
	return []uint16{m}
}

func TestNoFailuresNothingHappens(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)
	eff, ev := m.Step(t0, allGood())
	if eff[0] != 0b111 || len(ev) != 0 {
		t.Fatalf("eff=%b eventos=%d", eff[0], len(ev))
	}
}

// Microcorte: falla corta que se recupera dentro de la gracia. La mascara
// efectiva queda intacta y no se abre corte, pero queda anotado.
func TestSimpleMicrocut(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)

	eff, _ := m.Step(t0, failureMask(1))
	if eff[0] != 0b111 {
		t.Fatalf("dentro de la gracia la mascara efectiva queda intacta, hubo %b", eff[0])
	}
	eff, ev := m.Step(t0.Add(2*time.Second), allGood())
	if eff[0] != 0b111 {
		t.Fatalf("recuperado: %b", eff[0])
	}
	if len(ev) != 1 || ev[0].Kind != Microcut {
		t.Fatalf("se esperaba un microcorte anotado, hubo %+v", ev)
	}
	if m.Microcuts() != 1 {
		t.Fatalf("contador de microcortes: %d", m.Microcuts())
	}
	if ev[0].Vars[0] != "b" {
		t.Fatalf("la variable afectada era b, hubo %v", ev[0].Vars)
	}
}

// Si la falla supera la gracia, se abre corte con inicio RETROACTIVO al momento
// en que empezo a fallar, no a cuando vencio la gracia.
func TestEscalatesToRetroactiveOutage(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)

	m.Step(t0, failureMask(1))
	eff, ev := m.Step(t0.Add(6*time.Second), failureMask(1))
	if eff[0]&0b010 != 0 {
		t.Fatalf("pasada la gracia el bit tiene que caer, mascara %b", eff[0])
	}
	if len(ev) != 1 || ev[0].Kind != OutageOpened {
		t.Fatalf("se esperaba apertura de corte, hubo %+v", ev)
	}
	if !ev[0].Start.Equal(t0) {
		t.Fatalf("el inicio tiene que ser retroactivo a %v, fue %v", t0, ev[0].Start)
	}
}

// Si el episodio escala a corte real, NO se anota ademas como microcorte.
func TestEscalationDoesNotCountAsMicrocut(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)
	m.Step(t0, failureMask(1))
	m.Step(t0.Add(6*time.Second), failureMask(1))
	m.Step(t0.Add(7*time.Second), allGood())
	if m.Microcuts() != 0 {
		t.Fatalf("una escalada a corte no es microcorte, contador: %d", m.Microcuts())
	}
}

func TestOutageClosesOnRecovery(t *testing.T) {
	m := NewMachine(varNames, 0)
	t0 := time.Unix(1755000000, 0)
	m.Step(t0, failureMask(0))
	_, ev := m.Step(t0.Add(time.Second), allGood())
	if len(ev) != 1 || ev[0].Kind != OutageClosed {
		t.Fatalf("se esperaba cierre de corte, hubo %+v", ev)
	}
}

func TestTotalVsPartialOutage(t *testing.T) {
	m := NewMachine(varNames, 0)
	t0 := time.Unix(1755000000, 0)
	_, ev := m.Step(t0, failureMask(0, 1, 2))
	if ev[0].Kind != OutageOpened {
		t.Fatalf("evento: %+v", ev[0])
	}
	if len(ev[0].Vars) != 3 {
		t.Fatalf("un corte total afecta a las 3 variables, hubo %v", ev[0].Vars)
	}
}

func TestMicrocutMultiVariable(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)
	m.Step(t0, failureMask(0))
	m.Step(t0.Add(time.Second), failureMask(1))
	_, ev := m.Step(t0.Add(2*time.Second), allGood())
	if len(ev) != 1 || ev[0].Kind != Microcut {
		t.Fatalf("se esperaba un microcorte, hubo %+v", ev)
	}
	if len(ev[0].Vars) != 2 {
		t.Fatalf("el microcorte acumula las dos variables, hubo %v", ev[0].Vars)
	}
}

func TestZeroGraceDisablesMicrocuts(t *testing.T) {
	m := NewMachine(varNames, 0)
	t0 := time.Unix(1755000000, 0)
	eff, ev := m.Step(t0, failureMask(1))
	if eff[0]&0b010 != 0 {
		t.Fatal("con gracia 0 el bit cae en el mismo ciclo")
	}
	if len(ev) != 1 || ev[0].Kind != OutageOpened {
		t.Fatalf("con gracia 0 se abre corte directo, hubo %+v", ev)
	}
}
```

- [ ] **Step 2: Correr los tests y verificar que fallan**

Run: `go test ./internal/poller/`
Expected: FAIL, `undefined: NewMachine`

- [ ] **Step 3: Implementar**

`internal/poller/state.go`:
```go
// Package poller implementa el ciclo de poleo y la logica de cortes.
package poller

import "time"

type EventKind string

const (
	OutageOpened  EventKind = "corte_abierto"
	OutageUpdated EventKind = "corte_actualizado"
	OutageClosed  EventKind = "corte_cerrado"
	Microcut      EventKind = "microcorte"
)

// Event es algo que la historia tiene que registrar.
type Event struct {
	Kind   EventKind
	Start  time.Time
	End    time.Time
	Vars   []string
	Cycles int
	Total  bool
}

// Machine decide, a partir de la mascara cruda de cada ciclo, cual es la
// mascara efectiva que se publica y que eventos se registran.
//
// No hace I/O: recibe el timestamp y la mascara, devuelve decisiones. Es lo que
// permite testear toda la logica de cortes con secuencias sinteticas.
type Machine struct {
	names []string
	grace time.Duration

	failSince    []time.Time // por variable, cuando empezo a fallar (cero = no falla)
	inOutage     bool
	outageVars   map[string]bool
	outageCycles int

	microSince  time.Time
	microVars   map[string]bool
	microCycles int
	prevRawBad  bool

	microcuts int
}

func NewMachine(names []string, grace time.Duration) *Machine {
	return &Machine{
		names:      names,
		grace:      grace,
		failSince:  make([]time.Time, len(names)),
		outageVars: map[string]bool{},
		microVars:  map[string]bool{},
	}
}

func (m *Machine) Microcuts() int { return m.microcuts }

func (m *Machine) bit(mask []uint16, i int) bool {
	if i/16 >= len(mask) {
		return false
	}
	return mask[i/16]&(1<<(i%16)) != 0
}

func (m *Machine) allOK(mask []uint16) bool {
	for i := range m.names {
		if !m.bit(mask, i) {
			return false
		}
	}
	return true
}

// Step procesa un ciclo. Devuelve la mascara efectiva a publicar y los eventos.
func (m *Machine) Step(ts time.Time, raw []uint16) ([]uint16, []Event) {
	n := len(m.names)
	eff := make([]uint16, (n+15)/16)
	var failedNow []string

	for i := range m.names {
		if m.bit(raw, i) {
			m.failSince[i] = time.Time{}
			eff[i/16] |= 1 << (i % 16)
			continue
		}
		if m.failSince[i].IsZero() {
			m.failSince[i] = ts
		}
		// Dentro de la gracia se sigue publicando el ultimo valor como valido.
		if m.grace > 0 && ts.Sub(m.failSince[i]) <= m.grace {
			eff[i/16] |= 1 << (i % 16)
		} else {
			failedNow = append(failedNow, m.names[i])
		}
	}

	var events []Event
	rawBad := !m.allOK(raw)

	// Acumulador de microcorte: episodios de falla cruda que todavia no
	// escalaron a corte real.
	if rawBad && !m.inOutage {
		if m.microSince.IsZero() {
			m.microSince = ts
		}
		for i := range m.names {
			if !m.bit(raw, i) {
				m.microVars[m.names[i]] = true
			}
		}
		m.microCycles++
	}
	recovered := !rawBad && m.prevRawBad && !m.inOutage
	m.prevRawBad = rawBad

	switch {
	case len(failedNow) > 0:
		if !m.inOutage {
			// Inicio retroactivo: cuando empezo a fallar, no cuando vencio la gracia.
			start := ts
			for i := range m.names {
				if !m.failSince[i].IsZero() && m.failSince[i].Before(start) {
					start = m.failSince[i]
				}
			}
			m.inOutage = true
			m.outageCycles = 1
			m.outageVars = map[string]bool{}
			for _, v := range failedNow {
				m.outageVars[v] = true
			}
			events = append(events, Event{
				Kind: OutageOpened, Start: start, Vars: m.ordered(m.outageVars),
				Cycles: 1, Total: len(failedNow) == len(m.names),
			})
			// El episodio escalo: ya no es microcorte.
			m.resetMicro()
		} else {
			for _, v := range failedNow {
				m.outageVars[v] = true
			}
			m.outageCycles++
			events = append(events, Event{
				Kind: OutageUpdated, Vars: m.ordered(m.outageVars),
				Cycles: m.outageCycles, Total: len(failedNow) == len(m.names),
			})
		}
	case m.inOutage:
		m.inOutage = false
		events = append(events, Event{Kind: OutageClosed, End: ts, Cycles: m.outageCycles})
		m.resetMicro()
	case recovered && !m.microSince.IsZero():
		m.microcuts++
		events = append(events, Event{
			Kind: Microcut, Start: m.microSince, End: ts,
			Vars: m.ordered(m.microVars), Cycles: m.microCycles,
		})
		m.resetMicro()
	}
	return eff, events
}

func (m *Machine) resetMicro() {
	m.microSince = time.Time{}
	m.microVars = map[string]bool{}
	m.microCycles = 0
}

// ordered devuelve los nombres en el orden de declaracion del equipo, para que
// el registro de cortes sea estable y comparable entre corridas.
func (m *Machine) ordered(set map[string]bool) []string {
	var out []string
	for _, n := range m.names {
		if set[n] {
			out = append(out, n)
		}
	}
	return out
}
```

- [ ] **Step 4: Correr los tests y verificar que pasan**

Run: `go test ./internal/poller/ -v`
Expected: PASS los ocho

- [ ] **Step 5: Commit**

```bash
git add internal/poller/state.go internal/poller/state_test.go
git commit -m "Maquina de cortes, gracia y microcortes"
```

---

### Task 11: Persistencia SQLite

**Files:**
- Create: `internal/history/history.go`
- Test: `internal/history/history_test.go`

**Interfaces:**
- Consumes: `poller.Event` (Tarea 10)
- Produces:
  - `type DB struct{ ... }`, `func Open(path string) (*DB, error)`, `func (db *DB) Close() error`
  - `func (db *DB) Heartbeat(dev string, ts time.Time, cycle uint16) error`
  - `func (db *DB) LastHeartbeat(dev string) (time.Time, bool)`
  - `func (db *DB) RecordEvent(dev string, ev poller.Event) error`
  - `func (db *DB) RecordEvidence(dev string, ts time.Time, cycle uint16, mask []uint16, values map[string]float64) error`
  - `func (db *DB) DetectGap(dev string, now time.Time, threshold time.Duration) error`
  - `func (db *DB) Outages(limit int) ([]Outage, error)`

- [ ] **Step 1: Agregar la dependencia**

```bash
go get modernc.org/sqlite
```

Verificar que sigue compilando sin cgo: `CGO_ENABLED=0 go build ./...`

- [ ] **Step 2: Escribir los tests que fallan**

`internal/history/history_test.go`:
```go
package history

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/poller"
)

func openTemp(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("no abre: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestHeartbeat(t *testing.T) {
	db := openTemp(t)
	ts := time.Unix(1755000000, 0).UTC()
	if err := db.Heartbeat("AMB", ts, 42); err != nil {
		t.Fatal(err)
	}
	got, ok := db.LastHeartbeat("AMB")
	if !ok || !got.Equal(ts) {
		t.Fatalf("latido incorrecto: %v ok=%v", got, ok)
	}
}

func TestHeartbeatDoesNotGrow(t *testing.T) {
	db := openTemp(t)
	t0 := time.Unix(1755000000, 0).UTC()
	for i := 0; i < 50; i++ {
		db.Heartbeat("AMB", t0.Add(time.Duration(i)*time.Second), uint16(i))
	}
	var n int
	if err := db.sql.QueryRow(`SELECT COUNT(*) FROM estado`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("el latido tiene que ser una sola fila por equipo, hay %d", n)
	}
}

func TestRecordOutage(t *testing.T) {
	db := openTemp(t)
	t0 := time.Unix(1755000000, 0).UTC()
	err := db.RecordEvent("AMB", poller.Event{
		Kind: poller.OutageOpened, Start: t0, Vars: []string{"TempExterior"}, Cycles: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RecordEvent("AMB", poller.Event{Kind: poller.OutageClosed, End: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	outs, err := db.Outages(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(outs) != 1 {
		t.Fatalf("se esperaba 1 corte, hubo %d", len(outs))
	}
	if outs[0].End == "" {
		t.Fatal("el corte tenia que quedar cerrado")
	}
	if outs[0].Device != "AMB" {
		t.Fatalf("equipo incorrecto: %q", outs[0].Device)
	}
}

func TestMicrocutIsRecordedClosed(t *testing.T) {
	db := openTemp(t)
	t0 := time.Unix(1755000000, 0).UTC()
	db.RecordEvent("AMB", poller.Event{
		Kind: poller.Microcut, Start: t0, End: t0.Add(3 * time.Second),
		Vars: []string{"TempExterior"}, Cycles: 3,
	})
	outs, _ := db.Outages(10)
	if len(outs) != 1 || outs[0].Kind != "microcorte" || outs[0].End == "" {
		t.Fatalf("microcorte mal registrado: %+v", outs)
	}
}

func TestDetectGap(t *testing.T) {
	db := openTemp(t)
	t0 := time.Unix(1755000000, 0).UTC()
	db.Heartbeat("AMB", t0, 1)
	// El gateway estuvo caido una hora.
	if err := db.DetectGap("AMB", t0.Add(time.Hour), 15*time.Second); err != nil {
		t.Fatal(err)
	}
	outs, _ := db.Outages(10)
	if len(outs) != 1 || outs[0].Kind != "gateway" {
		t.Fatalf("se esperaba un corte de tipo gateway, hubo %+v", outs)
	}
}

func TestDetectGapDoesNotRecordIfBrief(t *testing.T) {
	db := openTemp(t)
	t0 := time.Unix(1755000000, 0).UTC()
	db.Heartbeat("AMB", t0, 1)
	db.DetectGap("AMB", t0.Add(3*time.Second), 15*time.Second)
	outs, _ := db.Outages(10)
	if len(outs) != 0 {
		t.Fatalf("un reinicio rapido no es corte, hubo %+v", outs)
	}
}

func TestEvidence(t *testing.T) {
	db := openTemp(t)
	t0 := time.Unix(1755000000, 0).UTC()
	err := db.RecordEvidence("AMB", t0, 5, []uint16{0x7FFB}, map[string]float64{"TempExterior": 25.5})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	db.sql.QueryRow(`SELECT COUNT(*) FROM evidencia`).Scan(&n)
	if n != 1 {
		t.Fatalf("se esperaba 1 fila de evidencia, hay %d", n)
	}
}
```

- [ ] **Step 3: Correr los tests y verificar que fallan**

Run: `go test ./internal/history/`
Expected: FAIL, `undefined: Open`

- [ ] **Step 4: Implementar**

`internal/history/history.go`:
```go
// Package history persiste cortes y evidencia de fallas en SQLite.
//
// Se historizan SOLO los ciclos con falla: a 1 poleo/s, guardar todo da
// decenas de millones de filas al año. Los valores en regimen normal los
// historiza el SCADA, que para eso esta.
package history

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"github.com/juanandresdavila/modbus-mapper/internal/poller"
)

// Outage es un corte o microcorte registrado. Los campos Go van en ingles;
// las etiquetas json (y las columnas de la base) quedan en castellano, que es
// el idioma del resto de la salida de este programa.
type Outage struct {
	ID        int64  `json:"id"`
	Device    string `json:"equipo"`
	Start     string `json:"inicio"`
	End       string `json:"fin"`
	Kind      string `json:"tipo"`
	Variables string `json:"variables"`
	Cycles    int    `json:"ciclos"`
}

type DB struct {
	sql *sql.DB
	// corte abierto por equipo
	openID map[string]int64
}

const schema = `
CREATE TABLE IF NOT EXISTS cortes (
  id INTEGER PRIMARY KEY, equipo TEXT NOT NULL, inicio TEXT NOT NULL,
  fin TEXT, tipo TEXT NOT NULL, variables TEXT, ciclos INTEGER
);
CREATE INDEX IF NOT EXISTS idx_cortes_equipo ON cortes(equipo, inicio);
CREATE TABLE IF NOT EXISTS evidencia (
  ts TEXT NOT NULL, equipo TEXT NOT NULL, ciclo INTEGER,
  mascara TEXT, valores TEXT
);
CREATE INDEX IF NOT EXISTS idx_evidencia_ts ON evidencia(equipo, ts);
CREATE TABLE IF NOT EXISTS estado (
  equipo TEXT PRIMARY KEY, last_ts TEXT, last_cycle INTEGER
);
`

func Open(path string) (*DB, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	sq, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	if _, err := sq.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		return nil, err
	}
	if _, err := sq.Exec(schema); err != nil {
		return nil, fmt.Errorf("creando el esquema: %w", err)
	}
	return &DB{sql: sq, openID: map[string]int64{}}, nil
}

func (db *DB) Close() error { return db.sql.Close() }

func iso(t time.Time) string { return t.Format(time.RFC3339) }

func (db *DB) Heartbeat(dev string, ts time.Time, cycle uint16) error {
	_, err := db.sql.Exec(
		`INSERT INTO estado (equipo, last_ts, last_cycle) VALUES (?, ?, ?)
		 ON CONFLICT(equipo) DO UPDATE SET last_ts=excluded.last_ts, last_cycle=excluded.last_cycle`,
		dev, iso(ts), cycle)
	return err
}

func (db *DB) LastHeartbeat(dev string) (time.Time, bool) {
	var s string
	if err := db.sql.QueryRow(`SELECT last_ts FROM estado WHERE equipo = ?`, dev).Scan(&s); err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// DetectGap registra, al arrancar, que el gateway estuvo caido. Ademas cierra
// cualquier corte que haya quedado abierto de la corrida anterior.
func (db *DB) DetectGap(dev string, now time.Time, threshold time.Duration) error {
	last, ok := db.LastHeartbeat(dev)
	if !ok {
		return nil
	}
	if _, err := db.sql.Exec(
		`UPDATE cortes SET fin = ? WHERE equipo = ? AND fin IS NULL`, iso(last), dev); err != nil {
		return err
	}
	if gap := now.Sub(last); gap > threshold {
		_, err := db.sql.Exec(
			`INSERT INTO cortes (equipo, inicio, fin, tipo, variables, ciclos)
			 VALUES (?, ?, ?, 'gateway', 'todas', 0)`, dev, iso(last), iso(now))
		return err
	}
	return nil
}

func (db *DB) RecordEvent(dev string, ev poller.Event) error {
	switch ev.Kind {
	case poller.OutageOpened:
		kind := "parcial"
		if ev.Total {
			kind = "total"
		}
		res, err := db.sql.Exec(
			`INSERT INTO cortes (equipo, inicio, fin, tipo, variables, ciclos)
			 VALUES (?, ?, NULL, ?, ?, ?)`,
			dev, iso(ev.Start), kind, joinVars(ev.Vars), ev.Cycles)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		db.openID[dev] = id
		return nil

	case poller.OutageUpdated:
		id, ok := db.openID[dev]
		if !ok {
			return nil
		}
		kind := "parcial"
		if ev.Total {
			kind = "total"
		}
		_, err := db.sql.Exec(
			`UPDATE cortes SET variables = ?, ciclos = ?,
			 tipo = CASE WHEN tipo = 'total' THEN 'total' ELSE ? END WHERE id = ?`,
			joinVars(ev.Vars), ev.Cycles, kind, id)
		return err

	case poller.OutageClosed:
		id, ok := db.openID[dev]
		if !ok {
			return nil
		}
		delete(db.openID, dev)
		_, err := db.sql.Exec(`UPDATE cortes SET fin = ? WHERE id = ?`, iso(ev.End), id)
		return err

	case poller.Microcut:
		_, err := db.sql.Exec(
			`INSERT INTO cortes (equipo, inicio, fin, tipo, variables, ciclos)
			 VALUES (?, ?, ?, 'microcorte', ?, ?)`,
			dev, iso(ev.Start), iso(ev.End), joinVars(ev.Vars), ev.Cycles)
		return err
	}
	return nil
}

// RecordEvidence guarda la mascara CRUDA (sin gracia) a proposito: es lo que
// permite cuantificar los microcortes despues.
func (db *DB) RecordEvidence(dev string, ts time.Time, cycle uint16, mask []uint16, values map[string]float64) error {
	m, _ := json.Marshal(mask)
	v, _ := json.Marshal(values)
	_, err := db.sql.Exec(
		`INSERT INTO evidencia (ts, equipo, ciclo, mascara, valores) VALUES (?, ?, ?, ?, ?)`,
		iso(ts), dev, cycle, string(m), string(v))
	return err
}

func (db *DB) Outages(limit int) ([]Outage, error) {
	rows, err := db.sql.Query(
		`SELECT id, equipo, inicio, IFNULL(fin,''), tipo, IFNULL(variables,''), IFNULL(ciclos,0)
		 FROM cortes ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Outage
	for rows.Next() {
		var o Outage
		if err := rows.Scan(&o.ID, &o.Device, &o.Start, &o.End, &o.Kind, &o.Variables, &o.Cycles); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func joinVars(v []string) string {
	s := ""
	for i, n := range v {
		if i > 0 {
			s += ", "
		}
		s += n
	}
	return s
}
```

- [ ] **Step 5: Correr los tests y verificar que pasan**

Run: `go test ./internal/history/ -v`
Expected: PASS todos

- [ ] **Step 6: Verificar que sigue compilando sin cgo**

Run: `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./...`
Expected: sin errores. Si falla, la dependencia de SQLite es la incorrecta.

- [ ] **Step 7: Commit**

```bash
git add internal/history/ go.mod go.sum
git commit -m "Persistencia SQLite de cortes y evidencia, con equipo como dimension"
```

---

### Task 12: Poller con reconexión y watchdog

La otra mitad de la paridad de comportamiento: reconexión automática y watchdog tras la caída de enlace que motivó esta reescritura.

**Files:**
- Create: `internal/poller/poller.go`
- Test: `internal/poller/poller_test.go`

**Interfaces:**
- Consumes: `mbtcp.Dial`, `mbtcp.IsLinkDown`, `mbtcp.TestServer`, `device.*`, `store.Store`, `history.DB`, `Machine`
- Produces:
  - `type Poller struct{ ... }`
  - `func New(d *device.Device, st *store.Store, db *history.DB) *Poller`
  - `func (p *Poller) Run(ctx context.Context)`
  - `func (p *Poller) Stats() Stats` con `Cycles, FullOK, Reconnects, ConnectFails, Microcuts int`

- [ ] **Step 1: Escribir los tests que fallan**

`internal/poller/poller_test.go`:
```go
package poller

import (
	"context"
	"net"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
	"github.com/juanandresdavila/modbus-mapper/internal/history"
	"github.com/juanandresdavila/modbus-mapper/internal/mbtcp"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
)

func testDevice(addr string) *device.Device {
	host, port := splitHostPort(addr)
	return &device.Device{
		Name: "FAKE",
		Conn: device.ConnConfig{Host: host, Port: port, Timeout: 200 * time.Millisecond,
			BackoffInitial: 10 * time.Millisecond, BackoffMax: 50 * time.Millisecond},
		Poll:    device.PollConfig{Interval: 50 * time.Millisecond, Grace: 0, Watchdog: time.Second},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Compact, Base: 0, Diag: 10},
		Variables: []device.Variable{
			{Name: "v1", Unit: 1, FC: 3, Addr: 0, Type: device.Float32, Order: device.ABCD, Scale: 1},
			{Name: "v2", Unit: 1, FC: 3, Addr: 2, Type: device.Float32, Order: device.ABCD, Scale: 1},
		},
	}
}

func startPoller(t *testing.T, d *device.Device) (*Poller, *store.Store, context.CancelFunc) {
	t.Helper()
	db, err := history.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	st := store.New([]*device.Device{d})
	p := New(d, st, db)
	ctx, cancel := context.WithCancel(context.Background())
	go p.Run(ctx)
	t.Cleanup(func() { cancel(); db.Close() })
	return p, st, cancel
}

func waitFor(t *testing.T, cond func() bool, timeout time.Duration, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout esperando: %s", msg)
}

func TestPollsAndPublishes(t *testing.T) {
	srv := mbtcp.NewTestServer(t, fixedFloat(50.0))
	defer srv.Close()
	p, st, _ := startPoller(t, testDevice(srv.Addr()))

	waitFor(t, func() bool { return p.Stats().Cycles > 2 }, 2*time.Second, "que avance el ciclo")
	snap := st.Snapshot("FAKE")
	if snap.Values["v1"] != 50.0 {
		t.Fatalf("valor publicado incorrecto: %v", snap.Values["v1"])
	}
	if snap.Status != store.StatusOK {
		t.Fatalf("estado incorrecto: %v", snap.Status)
	}
}

// El enlace se cae y tiene que recuperarse solo, rapido: es la razon de ser
// de la reconexion automatica.
func TestReconnectsOnItsOwn(t *testing.T) {
	srv := mbtcp.NewTestServer(t, fixedFloat(50.0))
	defer srv.Close()
	p, st, _ := startPoller(t, testDevice(srv.Addr()))

	waitFor(t, func() bool { return p.Stats().Cycles > 2 }, 2*time.Second, "arranque")
	srv.Drop()

	waitFor(t, func() bool { return p.Stats().Reconnects > 0 }, 2*time.Second, "que detecte la caida")
	waitFor(t, func() bool {
		return st.Snapshot("FAKE").Status == store.StatusOK
	}, 3*time.Second, "que se recupere solo")
}

// Lo que fallaba antes: el ciclo dejaba de avanzar y la mascara quedaba
// congelada publicando "todo OK" sobre un socket muerto.
func TestCycleKeepsAdvancingWhileDeviceIsDown(t *testing.T) {
	srv := mbtcp.NewTestServer(t, fixedFloat(1))
	p, st, _ := startPoller(t, testDevice(srv.Addr()))
	waitFor(t, func() bool { return p.Stats().Cycles > 2 }, 2*time.Second, "arranque")

	srv.Close() // el equipo desaparece del todo
	before := p.Stats().Cycles
	time.Sleep(400 * time.Millisecond)

	if p.Stats().Cycles <= before {
		t.Fatal("el ciclo tiene que seguir avanzando con el equipo caido")
	}
	if snap := st.Snapshot("FAKE"); snap.Status == store.StatusOK {
		t.Fatal("con el equipo caido el estado NO puede seguir siendo OK")
	}
}

func TestVariableExceptionDoesNotAbortCycle(t *testing.T) {
	// v1 responde, v2 da excepcion: el ciclo sigue y la mascara marca solo v2.
	srv := mbtcp.NewTestServer(t, func(fc, unit byte, addr, count uint16) ([]byte, *mbtcp.SlaveError) {
		if addr >= 2 {
			return nil, &mbtcp.SlaveError{Function: fc, Code: 2}
		}
		return []byte{0x42, 0x48, 0x00, 0x00}, nil // 50.0
	})
	defer srv.Close()

	d := testDevice(srv.Addr())
	p, st, _ := startPoller(t, d)
	waitFor(t, func() bool { return p.Stats().Cycles > 3 }, 2*time.Second, "arranque")

	snap := st.Snapshot("FAKE")
	if snap.Status != store.StatusPartial {
		t.Fatalf("se esperaba estado parcial, hubo %v", snap.Status)
	}
	if snap.Values["v1"] != 50.0 {
		t.Fatalf("v1 tenia que leerse igual: %v", snap.Values["v1"])
	}
}

func fixedFloat(v float32) mbtcp.Handler {
	return func(fc, unit byte, addr, count uint16) ([]byte, *mbtcp.SlaveError) {
		out := make([]byte, 0, count*2)
		for i := uint16(0); i < count; i += 2 {
			b := device.EncodeFloat32(float64(v))
			out = append(out, byte(b[0]>>8), byte(b[0]), byte(b[1]>>8), byte(b[1]))
		}
		return out[:count*2], nil
	}
}

func splitHostPort(addr string) (string, int) {
	h, p, _ := net.SplitHostPort(addr)
	n, _ := strconv.Atoi(p)
	return h, n
}
```

- [ ] **Step 2: Correr los tests y verificar que fallan**

Run: `go test ./internal/poller/ -run TestPolls`
Expected: FAIL, `undefined: New`

- [ ] **Step 3: Implementar**

`internal/poller/poller.go`:
```go
package poller

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
	"github.com/juanandresdavila/modbus-mapper/internal/history"
	"github.com/juanandresdavila/modbus-mapper/internal/mbtcp"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
)

type Stats struct {
	Cycles       int
	FullOK       int
	Reconnects   int
	ConnectFails int
	Microcuts    int
}

type Poller struct {
	dev    *device.Device
	store  *store.Store
	db     *history.DB
	m      *Machine
	blocks []device.Block

	mu    sync.Mutex
	stats Stats

	conn        mbtcp.Conn
	lastGood    time.Time
	backoff     time.Duration
	connTimes   []time.Time // para conexiones_por_minuto_max
	cycle       uint16
	witnessDone bool
}

func New(d *device.Device, st *store.Store, db *history.DB) *Poller {
	names := make([]string, len(d.Variables))
	for i, v := range d.Variables {
		names[i] = v.Name
	}
	return &Poller{
		dev:    d,
		store:  st,
		db:     db,
		m:      NewMachine(names, d.Poll.Grace),
		blocks: device.GroupBlocks(d.Variables, d.ProtocolOffset, 125),
	}
}

func (p *Poller) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.stats
	s.Microcuts = p.m.Microcuts()
	return s
}

func (p *Poller) Run(ctx context.Context) {
	if p.db != nil {
		threshold := 3 * p.dev.Poll.Interval
		if threshold < 15*time.Second {
			threshold = 15 * time.Second
		}
		if err := p.db.DetectGap(p.dev.Name, time.Now(), threshold); err != nil {
			slog.Error("no se pudo detectar el hueco de arranque", "equipo", p.dev.Name, "err", err)
		}
	}
	p.lastGood = time.Now()

	tick := time.NewTicker(p.dev.Poll.Interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			p.closeConn()
			return
		case <-tick.C:
			p.oneCycle()
		}
	}
}

// oneCycle nunca puede entrar en panico hacia arriba: si esta goroutine
// muriera, el proceso seguiria vivo publicando el ultimo valor bueno para
// siempre — exactamente el bug que motivo esta reescritura.
func (p *Poller) oneCycle() {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("panico en el ciclo de poleo, se continua", "equipo", p.dev.Name, "panico", r)
		}
	}()

	ts := time.Now()
	values, raw, unreachable := p.poll()

	eff, events := p.m.Step(ts, raw)
	p.cycle++

	st := store.StatusOK
	switch {
	case unreachable:
		st = store.StatusUnreachable
	case allZero(eff, len(p.dev.Variables)):
		st = store.StatusTotal
	case !allOnes(eff, len(p.dev.Variables)):
		st = store.StatusPartial
	}

	p.mu.Lock()
	p.stats.Cycles++
	if allOnes(raw, len(p.dev.Variables)) {
		p.stats.FullOK++
	}
	p.mu.Unlock()

	p.store.Update(p.dev.Name, values, eff, p.cycle, ts.Unix(), st)

	if p.db != nil {
		if err := p.db.Heartbeat(p.dev.Name, ts, p.cycle); err != nil {
			slog.Error("fallo el latido", "equipo", p.dev.Name, "err", err)
		}
		if !allOnes(raw, len(p.dev.Variables)) {
			if err := p.db.RecordEvidence(p.dev.Name, ts, p.cycle, raw, values); err != nil {
				slog.Error("fallo guardando evidencia", "equipo", p.dev.Name, "err", err)
			}
		}
		for _, ev := range events {
			if err := p.db.RecordEvent(p.dev.Name, ev); err != nil {
				slog.Error("fallo registrando el evento", "equipo", p.dev.Name, "err", err)
			}
		}
	}
	for _, ev := range events {
		switch ev.Kind {
		case OutageOpened:
			slog.Warn("CORTE iniciado", "equipo", p.dev.Name, "variables", ev.Vars, "desde", ev.Start)
		case OutageClosed:
			slog.Warn("CORTE terminado", "equipo", p.dev.Name)
		case Microcut:
			slog.Info("microcorte absorbido", "equipo", p.dev.Name, "variables", ev.Vars)
		}
	}
}

// poll hace un intento de poleo. Devuelve los valores leidos, la mascara cruda,
// y si el equipo resulto inalcanzable.
func (p *Poller) poll() (map[string]float64, []uint16, bool) {
	n := len(p.dev.Variables)
	raw := make([]uint16, (n+15)/16)
	values := map[string]float64{}

	if p.conn == nil {
		if !p.connect() {
			return values, raw, true
		}
	}
	for _, b := range p.blocks {
		unit := b.Unit
		if unit == 0 {
			unit = p.dev.Publish.Unit
		}
		data, err := p.conn.Read(b.FC, unit, b.Addr, b.Count)
		if err != nil {
			if mbtcp.IsLinkDown(err) {
				// Enlace caido: se aborta el ciclo entero y se cierra el
				// socket a mano para reconectar en el ciclo siguiente. Sin
				// esto, el cliente se queda creyendo que el socket vive (el
				// gotcha que motivo esta reescritura).
				slog.Warn("enlace caido, se aborta el ciclo", "equipo", p.dev.Name, "err", err)
				p.resetConn("enlace caido")
				return values, make([]uint16, len(raw)), true
			}
			// Excepcion de una lectura: baja el bit y el ciclo sigue.
			slog.Debug("lectura fallada", "equipo", p.dev.Name, "addr", b.Addr, "err", err)
			continue
		}
		p.decodeBlock(b, data, values, raw)
	}
	if len(values) > 0 {
		p.lastGood = time.Now()
	}
	p.checkWatchdog()
	return values, raw, false
}

func (p *Poller) decodeBlock(b device.Block, data []byte, values map[string]float64, raw []uint16) {
	for _, idx := range b.Vars {
		v := p.dev.Variables[idx]
		addr := int(v.Addr) + p.dev.ProtocolOffset
		var val float64
		var err error
		if v.FC == 1 || v.FC == 2 {
			bitIdx := addr - int(b.Addr)
			if bitIdx/8 >= len(data) {
				continue
			}
			bit := byte(0)
			if data[bitIdx/8]&(1<<(bitIdx%8)) != 0 {
				bit = 1
			}
			val, err = device.Decode(v.Type, v.Order, []byte{bit}, v.Scale)
		} else {
			off := (addr - int(b.Addr)) * 2
			nbytes := v.Type.Registers() * 2
			if off < 0 || off+nbytes > len(data) {
				continue
			}
			val, err = device.Decode(v.Type, v.Order, data[off:off+nbytes], v.Scale)
		}
		if err != nil {
			slog.Warn("no se pudo decodificar", "equipo", p.dev.Name, "variable", v.Name, "err", err)
			continue
		}
		if v.Witness != nil && !p.witnessDone {
			if val < v.Witness.Min || val > v.Witness.Max {
				slog.Error("VARIABLE TESTIGO FUERA DE RANGO: revisar offset_protocolo",
					"equipo", p.dev.Name, "variable", v.Name, "valor", val,
					"esperado", []float64{v.Witness.Min, v.Witness.Max})
				continue // no se publica un valor que sabemos mal
			}
			slog.Info("variable testigo verificada", "equipo", p.dev.Name, "variable", v.Name, "valor", val)
		}
		values[v.Name] = val
		raw[idx/16] |= 1 << (idx % 16)
	}
	p.witnessDone = true
}

// connect abre la conexion respetando el backoff y el limite de conexiones
// por minuto. Hay equipos que no toleran el churn de conexiones: abrir y
// cerrar sin descanso puede dejarlos rechazando Modbus un buen rato.
func (p *Poller) connect() bool {
	now := time.Now()
	if max := p.dev.Conn.MaxConnsPerMinute; max > 0 {
		var recent []time.Time
		for _, t := range p.connTimes {
			if now.Sub(t) < time.Minute {
				recent = append(recent, t)
			}
		}
		p.connTimes = recent
		if len(recent) >= max {
			slog.Debug("se posterga la reconexion por el limite por minuto",
				"equipo", p.dev.Name, "max", max)
			return false
		}
	}
	c, err := mbtcp.Dial(p.dev.Addr(), p.dev.Conn.Timeout)
	p.connTimes = append(p.connTimes, now)
	if err != nil {
		p.mu.Lock()
		p.stats.ConnectFails++
		p.mu.Unlock()
		slog.Error("no conecta", "equipo", p.dev.Name, "addr", p.dev.Addr(), "err", err)
		if p.backoff == 0 {
			p.backoff = p.dev.Conn.BackoffInitial
		} else if p.backoff < p.dev.Conn.BackoffMax {
			p.backoff *= 2
		}
		return false
	}
	p.backoff = 0
	p.conn = c
	slog.Info("conectado", "equipo", p.dev.Name, "addr", p.dev.Addr())
	return true
}

func (p *Poller) resetConn(motivo string) {
	p.closeConn()
	p.mu.Lock()
	p.stats.Reconnects++
	p.mu.Unlock()
	slog.Warn("se recrea la conexion", "equipo", p.dev.Name, "motivo", motivo)
}

func (p *Poller) closeConn() {
	if p.conn != nil {
		p.conn.Close()
		p.conn = nil
	}
}

// checkWatchdog recrea el cliente entero si paso demasiado sin ninguna lectura
// buena. Es la red por si aparece otra forma de socket zombi.
func (p *Poller) checkWatchdog() {
	if p.dev.Poll.Watchdog <= 0 {
		return
	}
	if time.Since(p.lastGood) > p.dev.Poll.Watchdog {
		p.resetConn("watchdog")
		p.lastGood = time.Now()
	}
}

func allOnes(mask []uint16, n int) bool {
	for i := 0; i < n; i++ {
		if i/16 >= len(mask) || mask[i/16]&(1<<(i%16)) == 0 {
			return false
		}
	}
	return true
}

func allZero(mask []uint16, n int) bool {
	for i := 0; i < n; i++ {
		if i/16 < len(mask) && mask[i/16]&(1<<(i%16)) != 0 {
			return false
		}
	}
	return true
}
```

- [ ] **Step 4: Correr los tests y verificar que pasan**

Run: `go test ./internal/poller/ -v -race`
Expected: PASS todos, sin carreras de datos

- [ ] **Step 5: Commit**

```bash
git add internal/poller/poller.go internal/poller/poller_test.go
git commit -m "Poller con reconexion, watchdog y aborto de ciclo ante caida de enlace"
```

---

### Task 13: HTTP — API y panel

**Files:**
- Create: `internal/web/web.go`, `internal/web/templates/index.html`, `internal/web/templates/cortes.html`
- Test: `internal/web/web_test.go`

**Interfaces:**
- Consumes: `store.Store`, `history.DB`, `poller.Poller`
- Produces:
  - `type Server struct{ ... }`, `func New(st *store.Store, db *history.DB, pollers map[string]*poller.Poller) *Server`
  - `func (s *Server) Handler() http.Handler`

- [ ] **Step 1: Escribir los tests que fallan**

`internal/web/web_test.go`:
```go
package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
	"github.com/juanandresdavila/modbus-mapper/internal/history"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
)

func buildHandler(t *testing.T) http.Handler {
	t.Helper()
	d := &device.Device{
		Name:    "AMB",
		Conn:    device.ConnConfig{Host: "h", Port: 502},
		Poll:    device.PollConfig{Interval: time.Second},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Compact, Base: 0, Diag: 10},
		Variables: []device.Variable{
			{Name: "TempExterior", FC: 3, Type: device.Float32, Order: device.ABCD, Scale: 1, Units: "C"},
		},
	}
	st := store.New([]*device.Device{d})
	st.Update("AMB", map[string]float64{"TempExterior": 25.5}, []uint16{1}, 3, time.Now().Unix(), store.StatusOK)
	db, err := history.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(st, db, nil).Handler()
}

func TestAPIValues(t *testing.T) {
	rec := httptest.NewRecorder()
	buildHandler(t).ServeHTTP(rec, httptest.NewRequest("GET", "/api/values", nil))
	if rec.Code != 200 {
		t.Fatalf("codigo %d", rec.Code)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("json invalido: %v", err)
	}
	if _, ok := out["AMB"]; !ok {
		t.Fatalf("falta el equipo AMB en la respuesta: %v", out)
	}
}

func TestAPIHealth(t *testing.T) {
	rec := httptest.NewRecorder()
	buildHandler(t).ServeHTTP(rec, httptest.NewRequest("GET", "/api/salud", nil))
	if rec.Code != 200 {
		t.Fatalf("codigo %d", rec.Code)
	}
	var out []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("json invalido: %v", err)
	}
	if len(out) != 1 || out[0]["equipo"] != "AMB" {
		t.Fatalf("salud incorrecta: %v", out)
	}
	if _, ok := out[0]["edad_dato_s"]; !ok {
		t.Fatal("falta la edad del dato, que es la mitad de cualquier alarma externa sobre este endpoint")
	}
}

func TestAPIOutages(t *testing.T) {
	rec := httptest.NewRecorder()
	buildHandler(t).ServeHTTP(rec, httptest.NewRequest("GET", "/api/cortes", nil))
	if rec.Code != 200 {
		t.Fatalf("codigo %d", rec.Code)
	}
}

func TestPanelResponds(t *testing.T) {
	for _, route := range []string{"/", "/cortes"} {
		rec := httptest.NewRecorder()
		buildHandler(t).ServeHTTP(rec, httptest.NewRequest("GET", route, nil))
		if rec.Code != 200 {
			t.Fatalf("%s dio codigo %d", route, rec.Code)
		}
	}
}

func TestUnknownRoute(t *testing.T) {
	rec := httptest.NewRecorder()
	buildHandler(t).ServeHTTP(rec, httptest.NewRequest("GET", "/nada", nil))
	if rec.Code != 404 {
		t.Fatalf("se esperaba 404, hubo %d", rec.Code)
	}
}
```

- [ ] **Step 2: Correr los tests y verificar que fallan**

Run: `go test ./internal/web/`
Expected: FAIL, `undefined: New`

- [ ] **Step 3: Crear las plantillas**

`internal/web/templates/index.html`:
```html
<!doctype html>
<meta charset="utf-8">
<title>modbus-mapper</title>
<style>
  body { font: 14px system-ui, sans-serif; margin: 1.5rem; background: #111; color: #eee; }
  h1 { font-size: 1.2rem; } h2 { font-size: 1rem; margin-bottom: .3rem; }
  .equipo { border: 1px solid #333; border-radius: 6px; padding: 1rem; margin-bottom: 1rem; }
  table { border-collapse: collapse; width: 100%; }
  td, th { padding: .25rem .5rem; text-align: left; border-bottom: 1px solid #222; }
  th { color: #888; font-weight: normal; }
  .num { text-align: right; font-variant-numeric: tabular-nums; }
  .badge { padding: .1rem .5rem; border-radius: 4px; font-size: .85rem; }
  .ok { background: #14532d; } .parcial { background: #78350f; }
  .total, .caido { background: #7f1d1d; }
  .mala { color: #f87171; }
  a { color: #93c5fd; }
</style>
<h1>modbus-mapper — <a href="/cortes">ver cortes</a></h1>
<div id="app">cargando…</div>
<script>
const ESTADOS = ["ok", "parcial", "total", "caido"];
const NOMBRES = ["OK", "PARCIAL", "TOTAL", "EQUIPO CAIDO"];

async function refrescar() {
  let datos;
  try {
    datos = await (await fetch("/api/values")).json();
  } catch (e) {
    document.getElementById("app").textContent = "sin conexion con el gateway";
    return;
  }
  const ahora = Math.floor(Date.now() / 1000);
  const partes = [];
  for (const [equipo, d] of Object.entries(datos)) {
    const clase = ESTADOS[d.estado] || "caido";
    const edad = d.epoch ? ahora - d.epoch : -1;
    const nombres = Object.keys(d.valores || {}).sort();
    const filas = nombres.map(n =>
      `<tr><td>${n}</td><td class="num">${Number(d.valores[n]).toFixed(3)}</td></tr>`
    ).join("");
    partes.push(`<div class="equipo">
      <h2>${equipo} <span class="badge ${clase}">${NOMBRES[d.estado] || "?"}</span></h2>
      <p>ciclo ${d.ciclo} · edad del dato ${edad}s · fallas ${d.fallas}
         ${d.stats ? `· reconexiones ${d.stats.Reconnects} · microcortes ${d.stats.Microcuts}` : ""}</p>
      <table><tr><th>variable</th><th class="num">valor</th></tr>${filas}</table>
    </div>`);
  }
  document.getElementById("app").innerHTML = partes.join("");
}
refrescar();
setInterval(refrescar, 2000);
</script>
```

`internal/web/templates/cortes.html`:
```html
<!doctype html>
<meta charset="utf-8">
<title>cortes — modbus-mapper</title>
<style>
  body { font: 14px system-ui, sans-serif; margin: 1.5rem; background: #111; color: #eee; }
  table { border-collapse: collapse; width: 100%; }
  td, th { padding: .3rem .6rem; text-align: left; border-bottom: 1px solid #222; }
  th { color: #888; font-weight: normal; }
  .microcorte { color: #86efac; }
  .total, .parcial { color: #f87171; }
  .gateway { color: #fbbf24; }
  .abierto { font-weight: bold; }
  a { color: #93c5fd; }
</style>
<h1>Cortes — <a href="/">volver al panel</a></h1>
<p><label>equipo: <select id="filtro"><option value="">todos</option></select></label></p>
<table id="tabla">
  <tr><th>equipo</th><th>tipo</th><th>inicio</th><th>fin</th><th>ciclos</th><th>variables</th></tr>
</table>
<script>
let cortes = [];

function pintar() {
  const eq = document.getElementById("filtro").value;
  const filas = cortes
    .filter(c => !eq || c.equipo === eq)
    .map(c => `<tr>
        <td>${c.equipo}</td>
        <td class="${c.tipo}">${c.tipo}</td>
        <td>${c.inicio}</td>
        <td class="${c.fin ? "" : "abierto"}">${c.fin || "EN CURSO"}</td>
        <td>${c.ciclos}</td>
        <td>${c.variables}</td>
      </tr>`).join("");
  document.getElementById("tabla").innerHTML =
    '<tr><th>equipo</th><th>tipo</th><th>inicio</th><th>fin</th><th>ciclos</th><th>variables</th></tr>' + filas;
}

async function cargar() {
  const d = await (await fetch("/api/cortes")).json();
  cortes = d.cortes || [];
  const equipos = [...new Set(cortes.map(c => c.equipo))];
  const sel = document.getElementById("filtro");
  const actual = sel.value;
  sel.innerHTML = '<option value="">todos</option>' +
    equipos.map(e => `<option ${e === actual ? "selected" : ""}>${e}</option>`).join("");
  pintar();
}
document.getElementById("filtro").addEventListener("change", pintar);
cargar();
setInterval(cargar, 10000);
</script>
```

Ambas se embeben con `//go:embed templates/*.html`, así el binario sigue siendo
un solo archivo para copiar.

- [ ] **Step 4: Implementar**

`internal/web/web.go`:
```go
// Package web sirve el panel y la API de diagnostico.
package web

import (
	"embed"
	"encoding/json"
	"html/template"
	"net/http"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/history"
	"github.com/juanandresdavila/modbus-mapper/internal/poller"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
)

//go:embed templates/*.html
var templatesFS embed.FS

type Server struct {
	store   *store.Store
	db      *history.DB
	pollers map[string]*poller.Poller
	tpl     *template.Template
}

func New(st *store.Store, db *history.DB, pollers map[string]*poller.Poller) *Server {
	return &Server{
		store:   st,
		db:      db,
		pollers: pollers,
		tpl:     template.Must(template.ParseFS(templatesFS, "templates/*.html")),
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/values", s.apiValues)
	mux.HandleFunc("GET /api/salud", s.apiHealth)
	mux.HandleFunc("GET /api/cortes", s.apiOutages)
	mux.HandleFunc("GET /cortes", s.page("cortes.html"))
	mux.HandleFunc("GET /{$}", s.page("index.html"))
	return mux
}

func (s *Server) page(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := s.tpl.ExecuteTemplate(w, name, nil); err != nil {
			http.Error(w, err.Error(), 500)
		}
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func (s *Server) apiValues(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	for _, name := range s.store.Devices() {
		snap := s.store.Snapshot(name)
		item := map[string]any{
			"valores": snap.Values,
			"ciclo":   snap.Cycle,
			"epoch":   snap.Epoch,
			"estado":  snap.Status,
			"fallas":  snap.Failed,
		}
		if p := s.pollers[name]; p != nil {
			item["stats"] = p.Stats()
		}
		out[name] = item
	}
	writeJSON(w, out)
}

// apiHealth existe para que un chequeo externo (alertas, monitoreo) no
// dependa de que el SCADA lo detecte por su cuenta: alcanza con pegarle a
// este endpoint para saber si algo dejo de actualizarse.
func (s *Server) apiHealth(w http.ResponseWriter, r *http.Request) {
	now := time.Now().Unix()
	out := []map[string]any{}
	for _, name := range s.store.Devices() {
		snap := s.store.Snapshot(name)
		age := int64(-1)
		if snap.Epoch > 0 {
			age = now - snap.Epoch
		}
		item := map[string]any{
			"equipo":      name,
			"estado":      snap.Status,
			"datos_ok":    snap.Status == store.StatusOK,
			"edad_dato_s": age,
			"ciclo":       snap.Cycle,
			"fallas":      snap.Failed,
		}
		if p := s.pollers[name]; p != nil {
			item["reconexiones"] = p.Stats().Reconnects
		}
		out = append(out, item)
	}
	writeJSON(w, out)
}

func (s *Server) apiOutages(w http.ResponseWriter, r *http.Request) {
	outs, err := s.db.Outages(200)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if outs == nil {
		outs = []history.Outage{}
	}
	writeJSON(w, map[string]any{"cortes": outs})
}
```

- [ ] **Step 5: Correr los tests y verificar que pasan**

Run: `go test ./internal/web/ -v`
Expected: PASS todos

- [ ] **Step 6: Commit**

```bash
git add internal/web/
git commit -m "Panel HTTP y API de diagnostico, con endpoint de salud por equipo"
```

---

### Task 14: Cablear el comando `serve`

**Files:**
- Modify: `cmd/modbus-mapper/main.go`
- Create: `cmd/modbus-mapper/serve.go`
- Test: `cmd/modbus-mapper/serve_test.go`

**Interfaces:**
- Consumes: todo lo anterior
- Produces: `func runServe(args []string) error`

- [ ] **Step 1: Escribir el test que falla**

`cmd/modbus-mapper/serve_test.go`:
```go
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const minimalYAML = `
equipo:
  nombre: PRUEBA
conexion: {host: 127.0.0.1, puerto: 15020, timeout: 200ms}
poleo: {intervalo: 100ms, watchdog: 1s}
publicar: {unit: 1, modo: compacto, base: 0, diagnostico: 10}
variables:
  - {nombre: v1, unit: 1, fc: 3, addr: 0, tipo: float32, orden: ABCD}
`

func TestRunServeRejectsInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	bad := strings.Replace(minimalYAML, "fc: 3", "fc: 6", 1) // funcion de escritura
	os.WriteFile(filepath.Join(dir, "malo.yaml"), []byte(bad), 0o644)

	err := runServe([]string{"--equipos", dir, "--listen-port", "0", "--http-port", "0"})
	if err == nil || !strings.Contains(err.Error(), "escritura") {
		t.Fatalf("se esperaba rechazo de la config, hubo: %v", err)
	}
}

func TestRunServeRejectsEmptyDir(t *testing.T) {
	err := runServe([]string{"--equipos", t.TempDir(), "--listen-port", "0", "--http-port", "0"})
	if err == nil {
		t.Fatal("un directorio sin equipos tiene que dar error")
	}
}
```

- [ ] **Step 2: Correr y verificar que falla**

Run: `go test ./cmd/modbus-mapper/`
Expected: FAIL, `undefined: runServe`

- [ ] **Step 3: Implementar**

`cmd/modbus-mapper/serve.go`:
```go
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/juanandresdavila/modbus-mapper/internal/config"
	"github.com/juanandresdavila/modbus-mapper/internal/history"
	"github.com/juanandresdavila/modbus-mapper/internal/mbtcp"
	"github.com/juanandresdavila/modbus-mapper/internal/poller"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
)

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	devicesDir := fs.String("equipos", "equipos", "directorio con las definiciones YAML")
	listenPort := fs.Int("listen-port", 5020, "puerto del servidor Modbus (solo lectura)")
	httpPort := fs.Int("http-port", 8080, "puerto del panel HTTP")
	dbPath := fs.String("db", "data/modbus_mapper.db", "ruta de la base SQLite")
	if err := fs.Parse(args); err != nil {
		return err
	}

	devs, err := config.LoadDir(*devicesDir)
	if err != nil {
		return fmt.Errorf("configuracion invalida: %w", err)
	}
	slog.Info("equipos cargados", "cantidad", len(devs))
	for _, d := range devs {
		slog.Info("equipo", "nombre", d.Name, "addr", d.Addr(),
			"variables", len(d.Variables), "unit_publicado", d.Publish.Unit, "modo", d.Publish.Mode)
	}

	db, err := history.Open(*dbPath)
	if err != nil {
		return fmt.Errorf("abriendo la base: %w", err)
	}
	defer db.Close()

	st := store.New(devs)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pollers := map[string]*poller.Poller{}
	for _, d := range devs {
		p := poller.New(d, st, db)
		pollers[d.Name] = p
		go p.Run(ctx)
	}

	mbLn, err := net.Listen("tcp", fmt.Sprintf(":%d", *listenPort))
	if err != nil {
		return fmt.Errorf("puerto Modbus %d: %w", *listenPort, err)
	}
	mbSrv := mbtcp.NewServer(st)
	go func() {
		slog.Info("servidor Modbus escuchando (SOLO LECTURA)", "addr", mbLn.Addr())
		if err := mbSrv.Serve(mbLn); err != nil {
			slog.Error("el servidor Modbus termino", "err", err)
		}
	}()

	httpLn, err := net.Listen("tcp", fmt.Sprintf(":%d", *httpPort))
	if err != nil {
		return fmt.Errorf("puerto HTTP %d: %w", *httpPort, err)
	}
	websrv := &http.Server{Handler: newWebHandler(st, db, pollers)}
	go func() {
		slog.Info("panel HTTP escuchando", "addr", httpLn.Addr())
		if err := websrv.Serve(httpLn); err != nil && err != http.ErrServerClosed {
			slog.Error("el servidor HTTP termino", "err", err)
		}
	}()

	<-ctx.Done()
	slog.Info("cerrando")
	mbSrv.Close()
	websrv.Shutdown(context.Background())
	return nil
}

func init() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
}
```

Agregar en `main.go` un helper `newWebHandler` que llame a `web.New(st, db, pollers).Handler()`, y cambiar el `case "serve"` para que llame a `runServe(os.Args[2:])` y salga con código 1 si devuelve error.

- [ ] **Step 4: Correr los tests y verificar que pasan**

Run: `go test ./... -race`
Expected: PASS todo el árbol

- [ ] **Step 5: Commit**

```bash
git add cmd/modbus-mapper/
git commit -m "Comando serve: carga equipos, levanta pollers, Modbus y HTTP"
```

---

### Task 15: YAML de ejemplo — equipo chico (AMB) y verificación de layout

El primero de los dos equipos de ejemplo: pocas variables, mezcla de enteros
con escala y float32, varios esclavos internos, publicación **compacta**, con
gracia por microcortes previstos.

**Files:**
- Create: `equipos/ejemplo-ambiental.yaml`
- Test: `internal/config/ejemplo_ambiental_test.go`

- [ ] **Step 1: Escribir el YAML del equipo de ejemplo**

`equipos/ejemplo-ambiental.yaml`:
```yaml
equipo:
  nombre: AMB
  descripcion: >
    Equipo de ejemplo: estacion ambiental ficticia con varios esclavos
    Modbus internos, mezcla de enteros escalados y float32, y microcortes
    previstos por diseno.

conexion:
  host: 192.0.2.10
  puerto: 502
  timeout: 2s
  reintentos: 0          # los reintentos internos inflan el ciclo, van siempre en 0

poleo:
  intervalo: 1s
  gracia: 5s              # microcortes previstos de unos segundos
  watchdog: 60s

publicar:
  unit: 1
  modo: compacto
  base: 0
  diagnostico: 10          # epoch(10-11) mascara(12) ciclo(13) fallas(14) estado(15)

variables:
  - {nombre: TempExterior,    unit: 10, fc: 3, addr: 3,   tipo: int16,   escala: 0.01, unidad: C}
  - {nombre: Humedad,         unit: 10, fc: 3, addr: 1,   tipo: int16,   escala: 0.1,  unidad: pct}
  - {nombre: Irradiancia,     unit: 11, fc: 3, addr: 100, tipo: float32, orden: ABCD,  unidad: W/m2}
  - {nombre: Presion,         unit: 12, fc: 3, addr: 50,  tipo: float32, orden: ABCD,  unidad: hPa}
  - {nombre: VelocidadViento, unit: 12, fc: 3, addr: 52,  tipo: float32, orden: ABCD,  unidad: m/s}
```

Ojo con `TempExterior` y `Humedad`: se publican en ese orden (direcciones 0 y
2), pero se leen de las direcciones 3 y 1 respectivamente. No es un error de
tipeo — el orden de publicación sigue al de la lista declarada, no al de
lectura.

- [ ] **Step 2: Escribir el test de layout**

`internal/config/ejemplo_ambiental_test.go`:
```go
package config

import (
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
)

// El layout publicado es un contrato: si cambia sin querer, cualquier cliente
// que ya este leyendo el mapa se rompe en silencio.
func TestExampleAMBLayout(t *testing.T) {
	d, err := LoadDevice("../../equipos/ejemplo-ambiental.yaml")
	if err != nil {
		t.Fatalf("no carga el YAML de ejemplo: %v", err)
	}
	expected := []struct {
		addr uint16
		name string
	}{
		{0, "TempExterior"}, {2, "Humedad"}, {4, "Irradiancia"}, {6, "Presion"}, {8, "VelocidadViento"},
	}
	if len(d.Variables) != len(expected) {
		t.Fatalf("se esperaban %d variables, el YAML declara %d", len(expected), len(d.Variables))
	}
	s := store.New([]*device.Device{d})
	for i, e := range expected {
		if d.Variables[i].Name != e.name {
			t.Errorf("posicion %d: se esperaba %s, hay %s", i, e.name, d.Variables[i].Name)
		}
		s.Update("AMB", map[string]float64{e.name: float64(i) + 0.5},
			[]uint16{0x1F}, 1, 1, store.StatusOK)
		regs, ok := s.ReadHolding(1, e.addr, 2)
		if !ok {
			t.Fatalf("%s tenia que publicarse en %d", e.name, e.addr)
		}
		got, _ := device.Decode(device.Float32, device.ABCD,
			[]byte{byte(regs[0] >> 8), byte(regs[0]), byte(regs[1] >> 8), byte(regs[1])}, 1)
		if got != float64(i)+0.5 {
			t.Errorf("%s: en la direccion %d hay %v", e.name, e.addr, got)
		}
	}
	if d.Publish.Diag != 10 {
		t.Errorf("el diagnostico del ejemplo va en 10, el YAML dice %d", d.Publish.Diag)
	}
	if d.Poll.Grace != 5*time.Second {
		t.Errorf("el equipo chico declara gracia por microcortes previstos, el YAML dice %v", d.Poll.Grace)
	}
}
```

- [ ] **Step 3: Correr el test**

Run: `go test ./internal/config/ -run TestExampleAMB -v`
Expected: PASS

- [ ] **Step 4: Probar contra un equipo falso local, nunca contra un equipo real**

Levantar un servidor Modbus falso (por ejemplo, uno chico armado con
`mbtcp.TestServer` o cualquier simulador Modbus) en `127.0.0.1`, apuntar el
`host` del YAML ahí temporalmente, y correr:

```bash
go run ./cmd/modbus-mapper serve --equipos equipos --listen-port 5021 --http-port 8081
```

Verificar en `http://localhost:8081` que el ciclo avanza y que las 5 variables
aparecen.

- [ ] **Step 5: Commit**

```bash
git add equipos/ejemplo-ambiental.yaml internal/config/ejemplo_ambiental_test.go
git commit -m "Equipo de ejemplo AMB (chico, compacto, con gracia) y test de layout"
```

---

### Task 16: YAML de ejemplo — equipo grande y frágil (PROT)

El segundo equipo de ejemplo: muchas variables, coils además de holding
registers, publicación **espejo**, sin gracia, con límite de conexiones por
minuto y variable testigo.

**Files:**
- Create: `equipos/ejemplo-proteccion.yaml`
- Test: `internal/config/ejemplo_proteccion_test.go`

- [ ] **Step 1: Escribir el YAML del equipo de ejemplo**

`equipos/ejemplo-proteccion.yaml`:
```yaml
equipo:
  nombre: PROT
  descripcion: >
    Equipo de ejemplo: rele de proteccion ficticio con muchas variables,
    coils ademas de holding registers, direcciones de fabricante en el
    rango 40000+, sin gracia y con limite de conexiones por minuto.

conexion:
  host: 192.0.2.11
  puerto: 502
  timeout: 3s
  reintentos: 0
  # equipos asi no toleran el churn de conexiones: abrir y cerrar sin
  # descanso puede dejarlos rechazando Modbus un buen rato
  conexiones_por_minuto_max: 6
  backoff: {inicial: 5s, maximo: 5m}

poleo:
  intervalo: 5s
  gracia: 0s
  watchdog: 120s

lectura:
  offset_protocolo: -40000   # HRF40048 -> registro 48, convencion del fabricante

publicar:
  unit: 1
  modo: espejo
  diagnostico: 41000

variables:
  # Coils de estado. Los de comando (apertura/cierre del interruptor,
  # direcciones 1-3) NO se declaran: este gateway no escribe, y tampoco
  # los queremos publicados.
  - {nombre: EstadoDisyuntor,        fc: 1, addr: 10, tipo: bool}
  - {nombre: AlarmaGeneral,          fc: 1, addr: 11, tipo: bool}
  - {nombre: AlarmaSobrecorriente,   fc: 1, addr: 12, tipo: bool}
  - {nombre: AlarmaSobretemperatura, fc: 1, addr: 13, tipo: bool}
  - {nombre: BloqueoRearme,          fc: 1, addr: 14, tipo: bool}
  - {nombre: ModoRemoto,             fc: 1, addr: 15, tipo: bool}
  - {nombre: FallaComunicacionCampo, fc: 1, addr: 16, tipo: bool}
  - {nombre: ProteccionActiva,       fc: 1, addr: 17, tipo: bool}
  # Holding registers, dos por variable (float32).
  - {nombre: Frecuencia,          fc: 3, addr: 40048, tipo: float32, orden: ABCD, unidad: Hz,
     testigo: {min: 45, max: 55}}
  - {nombre: TensionL1,           fc: 3, addr: 40050, tipo: float32, orden: ABCD, unidad: V}
  - {nombre: TensionL2,           fc: 3, addr: 40052, tipo: float32, orden: ABCD, unidad: V}
  - {nombre: TensionL3,           fc: 3, addr: 40054, tipo: float32, orden: ABCD, unidad: V}
  - {nombre: CorrienteL1,         fc: 3, addr: 40056, tipo: float32, orden: ABCD, unidad: A}
  - {nombre: CorrienteL2,         fc: 3, addr: 40058, tipo: float32, orden: ABCD, unidad: A}
  - {nombre: CorrienteL3,         fc: 3, addr: 40060, tipo: float32, orden: ABCD, unidad: A}
  - {nombre: PotenciaActiva,      fc: 3, addr: 40062, tipo: float32, orden: ABCD, unidad: kW}
  - {nombre: PotenciaReactiva,    fc: 3, addr: 40064, tipo: float32, orden: ABCD, unidad: kVAR}
  - {nombre: FactorPotencia,      fc: 3, addr: 40066, tipo: float32, orden: ABCD}
  - {nombre: TemperaturaTrafo,    fc: 3, addr: 40068, tipo: float32, orden: ABCD, unidad: C}
  - {nombre: TemperaturaAmbiente, fc: 3, addr: 40070, tipo: float32, orden: ABCD, unidad: C}
```

- [ ] **Step 2: Escribir los tests**

`internal/config/ejemplo_proteccion_test.go`:
```go
package config

import (
	"testing"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

func TestExamplePROTLoads(t *testing.T) {
	d, err := LoadDevice("../../equipos/ejemplo-proteccion.yaml")
	if err != nil {
		t.Fatalf("no carga: %v", err)
	}
	if len(d.Variables) != 20 {
		t.Fatalf("se esperaban 20 variables, el YAML declara %d", len(d.Variables))
	}
	if d.Publish.Mode != device.Mirror {
		t.Fatalf("el equipo grande publica en modo espejo, dice %q", d.Publish.Mode)
	}
	var coils, floats int
	for _, v := range d.Variables {
		switch v.Type {
		case device.Bool:
			coils++
		case device.Float32:
			floats++
		}
	}
	if coils != 8 || floats != 12 {
		t.Fatalf("se esperaban 8 coils y 12 floats, hubo %d y %d", coils, floats)
	}
}

// El testigo es lo que resuelve solo la duda del offset la primera vez que
// esto corra contra un equipo real: si el offset esta mal, la frecuencia no
// va a caer entre 45 y 55 Hz y el arranque lo grita.
func TestExamplePROTHasFrequencyWitness(t *testing.T) {
	d, _ := LoadDevice("../../equipos/ejemplo-proteccion.yaml")
	for _, v := range d.Variables {
		if v.Name == "Frecuencia" {
			if v.Witness == nil {
				t.Fatal("Frecuencia tiene que declarar testigo: es el registro conocido de ~50 Hz")
			}
			if v.Witness.Min > 45 || v.Witness.Max < 55 {
				t.Fatalf("el rango del testigo tiene que cubrir 45-55 Hz, es %v-%v", v.Witness.Min, v.Witness.Max)
			}
			return
		}
	}
	t.Fatal("falta la variable Frecuencia")
}

// Los coils de comando (apertura/cierre del interruptor) NO se declaran: este
// programa no escribe, y ni siquiera queremos esos coils en el mapa publicado.
func TestExamplePROTDoesNotDeclareCommandCoils(t *testing.T) {
	d, _ := LoadDevice("../../equipos/ejemplo-proteccion.yaml")
	for _, v := range d.Variables {
		if v.Addr <= 3 && v.FC == 1 {
			t.Fatalf("el coil %d (%s) seria un comando de interruptor y no tiene que estar en el mapa",
				v.Addr, v.Name)
		}
	}
}
```

- [ ] **Step 3: Correr los tests**

Run: `go test ./internal/config/ -run TestExamplePROT -v`
Expected: PASS los tres

- [ ] **Step 4: Verificar que AMB y PROT conviven en el unit 1**

Run: `go test ./internal/config/ -run TestValidateSet -v` y además una prueba manual:

```bash
go run ./cmd/modbus-mapper serve --equipos equipos --listen-port 5021 --http-port 8081
```

Expected: arranca sin errores de choque de direcciones. AMB ocupa 0-15 y PROT
desde 40048, ambos en el unit 1.

- [ ] **Step 5: Commit**

```bash
git add equipos/ejemplo-proteccion.yaml internal/config/ejemplo_proteccion_test.go
git commit -m "Equipo de ejemplo PROT (grande, con coils y modo espejo) y sus tests"
```

---

### Task 17: Despliegue y documentación

**Files:**
- Create: `deploy/modbus-mapper.service`
- Create/Modify: `README.md`, `CLAUDE.md`

- [ ] **Step 1: Unit de systemd genérico**

`deploy/modbus-mapper.service`:
```ini
[Unit]
Description=modbus-mapper — gateway Modbus multiequipo (solo lectura)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=modbusmapper
WorkingDirectory=/opt/modbus-mapper
ExecStart=/opt/modbus-mapper/bin/modbus-mapper serve \
  --equipos /opt/modbus-mapper/equipos \
  --listen-port 5020 \
  --http-port 8080 \
  --db /opt/modbus-mapper/data/modbus_mapper.db
Restart=always
RestartSec=5
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
```

No hay un servidor de referencia: `User`, las rutas y los puertos se ajustan
al entorno de cada instalación. Si ya hay un gateway anterior corriendo (por
ejemplo, la versión Python que este proyecto reemplaza), conviene levantar
este unit en un puerto distinto y compararlos en paralelo antes de tocar el
puerto de producción.

- [ ] **Step 2: Verificar el binario de Linux**

Run: `make linux && ls -la bin/`
Expected: binario estático, sin dependencias dinámicas

- [ ] **Step 3: Reescribir el README**

Qué es, cómo se agrega un equipo (con los dos YAML de ejemplo como referencia),
cómo se corre, cómo se instala como servicio, y qué significa cada campo del
bloque de diagnóstico. Dejar explícito que el gateway es de solo lectura y por
qué. Recordar que `equipos/` está gitignoreado salvo los `ejemplo-*.yaml`, y
que la configuración real de cada instalación no tiene respaldo en este repo.

- [ ] **Step 4: Actualizar CLAUDE.md**

Actualizar la sección "Project state" para reflejar que la implementación está
hecha (deja de decir "código sin escribir"). Los gotchas y las reglas de
dominio ya están documentados de forma genérica y no dependen de que se
complete este plan.

- [ ] **Step 5: Commit**

```bash
git add deploy/ README.md CLAUDE.md
git commit -m "Despliegue con systemd generico y documentacion de modbus-mapper"
```

---

## Verificación final antes de usar en producción

Antes de apuntar esto a equipos reales por primera vez:

1. `go test ./... -race` en verde.
2. Correr `serve` contra los dos equipos de ejemplo (o equivalentes propios)
   con un servidor Modbus falso local durante un rato largo, y confirmar que
   el ciclo avanza sin parar y que `reconexiones` no crece en régimen normal.
3. Si hay un gateway anterior al que este reemplaza, correr los dos en
   paralelo, en puertos distintos, y comparar `/api/values` de ambos durante
   varios días: los valores tienen que coincidir dentro del ruido de que
   polean en instantes distintos.
4. Para cada equipo nuevo, la primera corrida contra el equipo real es la que
   decide su `offset_protocolo`: mirar si la variable testigo cae dentro del
   rango declarado antes de confiar en el resto del mapa.
5. Recién con eso, apuntar el YAML real (en `equipos/`, gitignoreado) al
   equipo real y dejarlo correr.
