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
