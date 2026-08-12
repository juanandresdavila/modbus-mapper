package config

import (
	"testing"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

// Los dos ejemplos comparten unit ID (los dos declaran unit: 1) y se cargan
// juntos en cualquier despliegue real (LoadDir carga todo equipos/*.yaml de
// una): tienen que convivir sin pisarse. Se cargan y validan por separado
// (no con LoadDir sobre equipos/) para no depender de que el directorio
// tenga, ademas, equipos reales del usuario (gitignoreados, pero presentes
// en su clon local) -- solo interesan estos dos archivos.
func TestExamplesLoadTogetherWithoutCollisions(t *testing.T) {
	amb, err := LoadDevice("../../equipos/ejemplo-ambiental.yaml")
	if err != nil {
		t.Fatalf("no carga ejemplo-ambiental.yaml: %v", err)
	}
	prot, err := LoadDevice("../../equipos/ejemplo-proteccion.yaml")
	if err != nil {
		t.Fatalf("no carga ejemplo-proteccion.yaml: %v", err)
	}
	if amb.Publish.Unit != prot.Publish.Unit {
		t.Fatalf("el caso que importa es compartiendo unit: AMB=%d PROT=%d", amb.Publish.Unit, prot.Publish.Unit)
	}
	if err := ValidateSet([]*device.Device{amb, prot}); err != nil {
		t.Fatalf("AMB y PROT tienen que convivir en el mismo unit sin pisarse: %v", err)
	}
}
