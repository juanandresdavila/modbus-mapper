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

// Minor de la revision (grupo C): DCBA (orden de bytes totalmente invertido,
// ni ABCD ni word-swapped) es una opcion publicada del formato -- ver
// README, tabla de campos de variables -- sin ninguna cobertura.
func TestDecodeFloat32DCBA(t *testing.T) {
	// Mismo valor (50.0 = 0x42480000 big-endian/ABCD) con los 4 bytes en
	// orden totalmente invertido.
	got, err := Decode(Float32, DCBA, []byte{0x00, 0x00, 0x48, 0x42}, 1)
	if err != nil {
		t.Fatal(err)
	}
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
