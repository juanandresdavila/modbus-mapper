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

// Un frame con PDU vacia (longitud de cabecera == 1, solo el unit id, sin
// codigo de funcion) no puede generar una excepcion Modbus valida porque no
// hay funcion a la que responder. El servidor tiene que cortar esa conexion
// en vez de panicar indexando una PDU vacia -- y sobre todo, no puede tirar
// abajo el proceso entero: las demas conexiones tienen que seguir andando.
func TestServerEmptyPDUDoesNotCrashServer(t *testing.T) {
	addr, stop := startTestServer(t)
	defer stop()

	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("no conecta: %v", err)
	}
	// MBAP: txID=1, protocolo=0, longitud=1 (solo unit id), unit=1. Sin PDU.
	frame := []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x01}
	if _, err := raw.Write(frame); err != nil {
		t.Fatalf("no se pudo escribir el frame: %v", err)
	}
	buf := make([]byte, 1)
	raw.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := raw.Read(buf); err == nil {
		t.Fatal("se esperaba que el servidor cortara la conexion, no que respondiera")
	}
	raw.Close()

	// El servidor sigue en pie para otros clientes.
	c, err := Dial(addr, time.Second)
	if err != nil {
		t.Fatalf("el servidor no sobrevivio al frame malformado: %v", err)
	}
	defer c.Close()
	if _, err := c.Read(3, 1, 0, 1); err != nil {
		t.Fatalf("el servidor no sobrevivio al frame malformado: %v", err)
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
