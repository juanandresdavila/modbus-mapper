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
