package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/mbtcp"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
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

// TestStopModbusServerUnblocksServeEvenIfClosedFirst reproduce a proposito la
// carrera entre arranque y apagado del servidor Modbus: llama a
// stopModbusServer ANTES de que Serve() corra siquiera una vez, asi que el
// listener interno del *mbtcp.Server todavia es nil cuando srv.Close() se
// ejecuta. Sin el cierre directo del listener de por medio, esto deja a
// Serve() bloqueado para siempre en Accept() -- el bug que el helper existe
// para evitar. Puerto efimero (127.0.0.1:0), como pide la politica de tests.
func TestStopModbusServerUnblocksServeEvenIfClosedFirst(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("no se pudo abrir el listener: %v", err)
	}
	srv := mbtcp.NewServer(store.New(nil))

	// El orden importa: cerrar antes de que Serve() haya corrido ni una vez
	// es justo el escenario que dispara la carrera.
	stopModbusServer(srv, ln)

	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()

	select {
	case <-done:
		// Serve() volvio: no se colgo. Es lo unico que este test verifica --
		// no importa si volvio con error o sin el, ya que el listener se
		// cerro desde afuera y no por un apagado ordenado de Serve().
	case <-time.After(2 * time.Second):
		t.Fatal("Serve() se quedo colgado en Accept(): la carrera de arranque/apagado no esta resuelta")
	}
}
