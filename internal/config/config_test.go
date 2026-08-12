package config

import (
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

func TestLoadDevice(t *testing.T) {
	d, err := LoadDevice("testdata/ejemplo-min.yaml")
	if err != nil {
		t.Fatalf("error cargando: %v", err)
	}
	if d.Name != "EJEMPLO" {
		t.Fatalf("nombre incorrecto: %q", d.Name)
	}
	if d.Conn.Host != "192.0.2.10" || d.Conn.Port != 502 {
		t.Fatalf("conexion incorrecta: %s:%d", d.Conn.Host, d.Conn.Port)
	}
	if d.Poll.Interval != time.Second || d.Poll.Grace != 5*time.Second {
		t.Fatalf("poleo incorrecto: %v / %v", d.Poll.Interval, d.Poll.Grace)
	}
	if d.Publish.Mode != device.Compact || d.Publish.Diag != 30 {
		t.Fatalf("publicacion incorrecta: %v / %d", d.Publish.Mode, d.Publish.Diag)
	}
	if len(d.Variables) != 3 {
		t.Fatalf("se esperaban 3 variables, hubo %d", len(d.Variables))
	}
}

func TestLoadDeviceDefaults(t *testing.T) {
	d, _ := LoadDevice("testdata/ejemplo-min.yaml")
	v := d.Variables[0]
	if v.Order != device.ABCD {
		t.Errorf("el orden por defecto tiene que ser ABCD, es %q", v.Order)
	}
	if d.Variables[1].Scale != 1 {
		t.Errorf("la escala por defecto tiene que ser 1, es %v", d.Variables[1].Scale)
	}
}

func TestLoadDeviceWitness(t *testing.T) {
	d, _ := LoadDevice("testdata/ejemplo-min.yaml")
	w := d.Variables[2].Witness
	if w == nil {
		t.Fatal("la variable testigo no se cargo")
	}
	if w.Min != 45 || w.Max != 55 {
		t.Fatalf("rango del testigo incorrecto: %v-%v", w.Min, w.Max)
	}
}

func TestLoadDeviceMissingFile(t *testing.T) {
	if _, err := LoadDevice("testdata/no-existe.yaml"); err == nil {
		t.Fatal("un archivo inexistente tiene que dar error")
	}
}
