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

// NewServer arma un servidor Modbus TCP que sirve lecturas desde src.
func NewServer(src Source) *Server { return &Server{src: src} }

// Serve acepta conexiones sobre ln hasta que Close las corte. Cada conexion
// se atiende en su propia goroutine y vive mientras el cliente la sostenga.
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
				// Cierre ordenado desde Close(): no es un error del servidor.
				return nil
			}
			return err
		}
		go s.handle(conn)
	}
}

// Close corta el listener. El Accept() bloqueado en Serve termina con error,
// pero como closed ya quedo en true, Serve lo interpreta como cierre normal.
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
		if len(pdu) == 0 {
			// PDU vacia (length de cabecera == 1, solo unit id): no hay ni
			// siquiera un codigo de funcion para devolver en la excepcion.
			// Frame malformado: se corta la conexion en vez de arriesgar un
			// panic indexando pdu[0].
			return
		}
		resp := s.respond(unit, pdu)
		if _, err := conn.Write(EncodeRequest(txID, unit, resp)); err != nil {
			return
		}
	}
}

// respond arma la PDU de respuesta. El llamador (handle) ya garantizo que
// pdu tiene al menos 1 byte, asi que pdu[0] es seguro.
func (s *Server) respond(unit byte, pdu []byte) []byte {
	fc := pdu[0]
	if len(pdu) < 5 {
		return []byte{fc | 0x80, 3}
	}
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
		// Que el SCADA intente escribir es senal de una configuracion mal
		// hecha (un tag apuntando a la funcion equivocada): hay que
		// enterarse, no solo rechazarlo en silencio.
		slog.Warn("peticion de escritura rechazada: este gateway es de solo lectura por diseno",
			"funcion", fc, "unit", unit, "addr", addr, "cantidad", count)
		return []byte{fc | 0x80, 1}
	default:
		return []byte{fc | 0x80, 1}
	}
}
