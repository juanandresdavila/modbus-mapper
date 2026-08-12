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
