package config

import "testing"

// Un equipo que solo declara offset_protocolo (el caso de todos los YAML
// escritos antes de que existieran los campos por espacio) tiene que cargar
// con BitsOffset y RegistersOffset en nil, y OffsetFor tiene que resolver el
// general para cualquier variable -- la garantia de compatibilidad.
func TestLoadDeviceWithOnlyGeneralOffset(t *testing.T) {
	d, err := LoadDevice("testdata/offset-general.yaml")
	if err != nil {
		t.Fatalf("no carga: %v", err)
	}
	if d.BitsOffset != nil {
		t.Fatalf("sin offset_protocolo_bits en el YAML, BitsOffset tiene que quedar nil, dio %v", *d.BitsOffset)
	}
	if d.RegistersOffset != nil {
		t.Fatalf("sin offset_protocolo_registros en el YAML, RegistersOffset tiene que quedar nil, dio %v", *d.RegistersOffset)
	}
	if d.ProtocolOffset != -40000 {
		t.Fatalf("offset_protocolo mal cargado: %d", d.ProtocolOffset)
	}
	for _, v := range d.Variables {
		if got := d.OffsetFor(v); got != -40000 {
			t.Fatalf("%s (fc=%d): se esperaba que cayera al general -40000, dio %d", v.Name, v.FC, got)
		}
	}
}

// Con los dos campos por espacio declarados, cada variable tiene que
// resolver el suyo, no el general.
func TestLoadDeviceWithOffsetPerSpace(t *testing.T) {
	d, err := LoadDevice("testdata/offset-por-espacio.yaml")
	if err != nil {
		t.Fatalf("no carga: %v", err)
	}
	if d.BitsOffset == nil || *d.BitsOffset != -1 {
		t.Fatalf("offset_protocolo_bits mal cargado: %v", d.BitsOffset)
	}
	if d.RegistersOffset == nil || *d.RegistersOffset != -40000 {
		t.Fatalf("offset_protocolo_registros mal cargado: %v", d.RegistersOffset)
	}
	for _, v := range d.Variables {
		switch v.Name {
		case "Coil1":
			if got := d.OffsetFor(v); got != -1 {
				t.Fatalf("Coil1: se esperaba el offset de bits -1, dio %d", got)
			}
		case "Reg1":
			if got := d.OffsetFor(v); got != -40000 {
				t.Fatalf("Reg1: se esperaba el offset de registros -40000, dio %d", got)
			}
		}
	}
}
