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
