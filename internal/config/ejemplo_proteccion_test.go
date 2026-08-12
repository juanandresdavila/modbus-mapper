package config

import (
	"testing"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

func TestExamplePROTLoads(t *testing.T) {
	d, err := LoadDevice("../../equipos/ejemplo-proteccion.yaml")
	if err != nil {
		t.Fatalf("no carga: %v", err)
	}
	if len(d.Variables) != 20 {
		t.Fatalf("se esperaban 20 variables, el YAML declara %d", len(d.Variables))
	}
	if d.Publish.Mode != device.Mirror {
		t.Fatalf("el equipo grande publica en modo espejo, dice %q", d.Publish.Mode)
	}
	var coils, floats int
	for _, v := range d.Variables {
		switch v.Type {
		case device.Bool:
			coils++
		case device.Float32:
			floats++
		}
	}
	if coils != 8 || floats != 12 {
		t.Fatalf("se esperaban 8 coils y 12 floats, hubo %d y %d", coils, floats)
	}
}

// El testigo es lo que resuelve solo la duda del offset la primera vez que
// esto corra contra un equipo real: si el offset esta mal, la frecuencia no
// va a caer entre 45 y 55 Hz y el arranque lo grita.
func TestExamplePROTHasFrequencyWitness(t *testing.T) {
	d, _ := LoadDevice("../../equipos/ejemplo-proteccion.yaml")
	for _, v := range d.Variables {
		if v.Name == "Frecuencia" {
			if v.Witness == nil {
				t.Fatal("Frecuencia tiene que declarar testigo: es el registro conocido de ~50 Hz")
			}
			if v.Witness.Min > 45 || v.Witness.Max < 55 {
				t.Fatalf("el rango del testigo tiene que cubrir 45-55 Hz, es %v-%v", v.Witness.Min, v.Witness.Max)
			}
			return
		}
	}
	t.Fatal("falta la variable Frecuencia")
}

// Los coils de comando (apertura/cierre del interruptor) NO se declaran: este
// programa no escribe, y ni siquiera queremos esos coils en el mapa publicado.
func TestExamplePROTDoesNotDeclareCommandCoils(t *testing.T) {
	d, _ := LoadDevice("../../equipos/ejemplo-proteccion.yaml")
	for _, v := range d.Variables {
		if v.Addr <= 3 && v.FC == 1 {
			t.Fatalf("el coil %d (%s) seria un comando de interruptor y no tiene que estar en el mapa",
				v.Addr, v.Name)
		}
	}
}
