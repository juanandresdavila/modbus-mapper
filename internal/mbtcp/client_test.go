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
