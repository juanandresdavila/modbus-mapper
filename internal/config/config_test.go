package config

import (
	"strings"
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

// testdata/multi/ tiene tres equipos cuyo nombre de archivo no coincide con
// el orden alfabetico de su campo "nombre" (1-echo, 2-alfa, 3-bravo), a
// proposito: si LoadDir devolviera el orden de "nombre" en lugar del orden
// de archivo, estos tests lo detectarian.

func TestLoadDirReturnsAllDevices(t *testing.T) {
	devs, err := LoadDir("testdata/multi")
	if err != nil {
		t.Fatalf("error cargando directorio: %v", err)
	}
	if len(devs) != 3 {
		t.Fatalf("se esperaban 3 equipos, hubo %d", len(devs))
	}
}

func TestLoadDirAlphabeticalOrder(t *testing.T) {
	devs, err := LoadDir("testdata/multi")
	if err != nil {
		t.Fatalf("error cargando directorio: %v", err)
	}
	// Orden esperado: el de los nombres de archivo (1-echo, 2-alfa, 3-bravo),
	// no el alfabetico de los nombres de equipo.
	want := []string{"EQUIPO-ECHO", "EQUIPO-ALFA", "EQUIPO-BRAVO"}
	if len(devs) != len(want) {
		t.Fatalf("se esperaban %d equipos, hubo %d", len(want), len(devs))
	}
	for i, nombre := range want {
		if devs[i].Name != nombre {
			t.Errorf("posicion %d: se esperaba %q, hubo %q", i, nombre, devs[i].Name)
		}
	}
}

func TestLoadDirEmptyDirectory(t *testing.T) {
	dir := t.TempDir() // existe pero no tiene ningun .yaml
	if _, err := LoadDir(dir); err == nil {
		t.Fatal("un directorio sin YAML tiene que dar error, no una lista vacia")
	}
}

func TestLoadDirPropagatesFileError(t *testing.T) {
	// testdata/con-error/2-malo.yaml tiene un campo desconocido a proposito
	// (KnownFields la rechaza); testdata/con-error/1-bueno.yaml es valido.
	_, err := LoadDir("testdata/con-error")
	if err == nil {
		t.Fatal("un YAML invalido en el directorio tiene que hacer fallar LoadDir")
	}
	if !strings.Contains(err.Error(), "2-malo.yaml") {
		t.Fatalf("el error tiene que nombrar el archivo que fallo: %v", err)
	}
}

// --- Important de la revision: el valor por defecto del unit (esclavo
// Modbus omitido en el YAML) se tiene que resolver UNA SOLA VEZ, al cargar
// la configuracion, no cada vez que algo lo necesita. testdata/unit-omitido.yaml
// tiene tres variables contiguas del mismo esclavo real (unit 5): V1 y V3
// lo declaran explicito, V2 lo omite. ---

func TestLoadDeviceResolvesOmittedUnitToDeviceDefault(t *testing.T) {
	d, err := LoadDevice("testdata/unit-omitido.yaml")
	if err != nil {
		t.Fatalf("no carga: %v", err)
	}
	for _, v := range d.Variables {
		if v.Unit != 5 {
			t.Fatalf("variable %s: el unit omitido tiene que resolverse al del equipo (5), quedo en %d",
				v.Name, v.Unit)
		}
	}
}

// Repro exacto del hallazgo: si el 0 crudo (unit omitido) llegara sin
// resolver hasta GroupBlocks, V2 agruparia bajo una clave de esclavo
// distinta a V1 y V3 (que declaran unit=5 explicito) y el resultado serian
// DOS bloques -- el segundo releyendo registros que el primero ya trajo --
// en vez de una sola transaccion Modbus contra el mismo esclavo real.
func TestLoadDeviceOmittedUnitGroupsIntoSingleBlock(t *testing.T) {
	d, err := LoadDevice("testdata/unit-omitido.yaml")
	if err != nil {
		t.Fatalf("no carga: %v", err)
	}
	blocks := device.GroupBlocks(d, 125)
	if len(blocks) != 1 {
		t.Fatalf("las 3 variables contiguas del mismo esclavo (V2 con el unit omitido) tienen que "+
			"agrupar en un solo bloque, hubo %d", len(blocks))
	}
	if len(blocks[0].Vars) != 3 {
		t.Fatalf("el bloque tiene que cubrir las 3 variables, cubre %d", len(blocks[0].Vars))
	}
}
