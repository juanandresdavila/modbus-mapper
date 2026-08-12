package config

import (
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
)

// El layout publicado es un contrato: si cambia sin querer, cualquier cliente
// que ya este leyendo el mapa se rompe en silencio.
func TestExampleAMBLayout(t *testing.T) {
	d, err := LoadDevice("../../equipos/ejemplo-ambiental.yaml")
	if err != nil {
		t.Fatalf("no carga el YAML de ejemplo: %v", err)
	}
	expected := []struct {
		addr uint16
		name string
	}{
		{0, "TempExterior"}, {2, "Humedad"}, {4, "Irradiancia"}, {6, "Presion"}, {8, "VelocidadViento"},
	}
	if len(d.Variables) != len(expected) {
		t.Fatalf("se esperaban %d variables, el YAML declara %d", len(expected), len(d.Variables))
	}
	s := store.New([]*device.Device{d})
	for i, e := range expected {
		if d.Variables[i].Name != e.name {
			t.Errorf("posicion %d: se esperaba %s, hay %s", i, e.name, d.Variables[i].Name)
		}
		s.Update("AMB", map[string]float64{e.name: float64(i) + 0.5},
			[]uint16{0x1F}, 1, 1, store.StatusOK)
		regs, ok := s.ReadHolding(1, e.addr, 2)
		if !ok {
			t.Fatalf("%s tenia que publicarse en %d", e.name, e.addr)
		}
		got, _ := device.Decode(device.Float32, device.ABCD,
			[]byte{byte(regs[0] >> 8), byte(regs[0]), byte(regs[1] >> 8), byte(regs[1])}, 1)
		if got != float64(i)+0.5 {
			t.Errorf("%s: en la direccion %d hay %v", e.name, e.addr, got)
		}
	}
	if d.Publish.Diag != 10 {
		t.Errorf("el diagnostico del ejemplo va en 10, el YAML dice %d", d.Publish.Diag)
	}
	if d.Poll.Grace != 5*time.Second {
		t.Errorf("el equipo chico declara gracia por microcortes previstos, el YAML dice %v", d.Poll.Grace)
	}
}
