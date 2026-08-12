package config

import (
	"testing"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

// commandCoilMaxAddr es el limite de la tabla de comandos del fabricante:
// los coils 1-3 abren y cierran el interruptor (ver el YAML), y este
// programa no escribe nunca. Con offset_protocolo_bits (-1) numerando los
// coils de estado desde 10, esta comparacion vuelve a ser alcanzable: antes
// de que existieran los offsets por espacio, los coils se habian corrido a
// 40010+ para esquivar la limitacion de un solo offset por equipo, y esta
// misma comparacion (contra 3) quedo comparando dos rangos que nunca se
// podian tocar -- el test seguia en verde sin proteger nada.
const commandCoilMaxAddr = 3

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
		if v.FC == 1 && v.Addr <= commandCoilMaxAddr {
			t.Fatalf("el coil %d (%s) seria un comando de interruptor y no tiene que estar en el mapa",
				v.Addr, v.Name)
		}
	}
}

// La variable testigo (Frecuencia) tiene que seguir cayendo en un bloque de
// lectura que no sea el primero: es lo que ejercita la salvaguarda del
// testigo evaluada en todo bloque, no solo en el primero (ver
// TestWitnessCheckedEvenWhenNotInFirstBlock en internal/poller). Con PROT
// mezclando coils (fc=1) y holding registers (fc=3), GroupBlocks corta
// bloque nuevo al cambiar de funcion Modbus y los 8 coils ordenan antes que
// cualquier holding register, asi que Frecuencia -- la primera variable de
// holding -- siempre queda en el segundo bloque en adelante, sin que haga
// falta ningun hueco de direcciones artificial.
func TestExamplePROTWitnessNotInFirstBlock(t *testing.T) {
	d, err := LoadDevice("../../equipos/ejemplo-proteccion.yaml")
	if err != nil {
		t.Fatalf("no carga: %v", err)
	}
	blocks := device.GroupBlocks(d, 125)
	if len(blocks) < 2 {
		t.Fatalf("se esperaban al menos 2 bloques (coils y holding registers separados), hubo %d", len(blocks))
	}
	for _, idx := range blocks[0].Vars {
		if d.Variables[idx].Name == "Frecuencia" {
			t.Fatal("Frecuencia (la testigo) no puede caer en el primer bloque")
		}
	}
	found := false
	for _, b := range blocks[1:] {
		for _, idx := range b.Vars {
			if d.Variables[idx].Name == "Frecuencia" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("Frecuencia (la testigo) tiene que aparecer en algun bloque despues del primero")
	}
}
