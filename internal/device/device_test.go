package device

import "testing"

// Un equipo que solo declara el offset general (ProtocolOffset) -- todos los
// que existian antes de que BitsOffset/RegistersOffset existieran -- tiene
// que resolver el mismo desplazamiento para cualquier variable, sea del
// espacio de bits o del de registros. Es el requisito de compatibilidad: no
// puede haber un YAML que hoy funciona y deje de comportarse igual.
func TestOffsetForOnlyGeneralAppliesToBothSpaces(t *testing.T) {
	d := &Device{ProtocolOffset: -40000}
	coil := Variable{FC: 1, Addr: 40010}
	discrete := Variable{FC: 2, Addr: 40011}
	holding := Variable{FC: 3, Addr: 40048}
	input := Variable{FC: 4, Addr: 40048}
	for _, v := range []Variable{coil, discrete, holding, input} {
		if got := d.OffsetFor(v); got != -40000 {
			t.Fatalf("fc=%d: se esperaba el offset general -40000, dio %d", v.FC, got)
		}
	}
}

// Con los dos offsets especificos declarados, cada variable tiene que
// resolver el que corresponde a su espacio, no el general (que ademas ni
// hace falta declarar).
func TestOffsetForPerSpaceOverridesGeneral(t *testing.T) {
	bits := -1
	regs := -40000
	d := &Device{ProtocolOffset: -999, BitsOffset: &bits, RegistersOffset: &regs}

	coil := Variable{FC: 1, Addr: 10}
	discrete := Variable{FC: 2, Addr: 10}
	if got := d.OffsetFor(coil); got != -1 {
		t.Fatalf("coil (fc=1): se esperaba el offset de bits -1, dio %d", got)
	}
	if got := d.OffsetFor(discrete); got != -1 {
		t.Fatalf("entrada discreta (fc=2): se esperaba el offset de bits -1, dio %d", got)
	}

	holding := Variable{FC: 3, Addr: 40048}
	input := Variable{FC: 4, Addr: 40048}
	if got := d.OffsetFor(holding); got != -40000 {
		t.Fatalf("holding (fc=3): se esperaba el offset de registros -40000, dio %d", got)
	}
	if got := d.OffsetFor(input); got != -40000 {
		t.Fatalf("input (fc=4): se esperaba el offset de registros -40000, dio %d", got)
	}
}

// Declarar un solo espacio especifico no debe afectar al otro: el que no se
// declaro sigue cayendo en el general.
func TestOffsetForOneSpaceOverrideLeavesTheOtherOnGeneral(t *testing.T) {
	bits := -1
	d := &Device{ProtocolOffset: -40000, BitsOffset: &bits}

	if got := d.OffsetFor(Variable{FC: 1, Addr: 10}); got != -1 {
		t.Fatalf("el espacio de bits, con override, tenia que dar -1, dio %d", got)
	}
	if got := d.OffsetFor(Variable{FC: 3, Addr: 40048}); got != -40000 {
		t.Fatalf("el espacio de registros, sin override, tenia que caer al general -40000, dio %d", got)
	}
}

// Un override explicito en cero tiene que ganarle al general (que puede no
// ser cero): la ausencia del campo en el YAML (nil) es lo unico que cae al
// general, no el valor cero.
func TestOffsetForExplicitZeroOverrideWinsOverGeneral(t *testing.T) {
	zero := 0
	d := &Device{ProtocolOffset: -40000, BitsOffset: &zero}
	if got := d.OffsetFor(Variable{FC: 1, Addr: 10}); got != 0 {
		t.Fatalf("el override explicito en 0 tenia que ganar, dio %d", got)
	}
}
