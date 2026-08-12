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
