package poller

import (
	"testing"
	"time"
)

var varNames = []string{"a", "b", "c"}

func allGood() []uint16 { return []uint16{0b111} }
func failureMask(bits ...int) []uint16 {
	m := uint16(0b111)
	for _, b := range bits {
		m &^= 1 << b
	}
	return []uint16{m}
}

func TestNoFailuresNothingHappens(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)
	eff, ev := m.Step(t0, allGood(), false)
	if eff[0] != 0b111 || len(ev) != 0 {
		t.Fatalf("eff=%b eventos=%d", eff[0], len(ev))
	}
}

// Microcorte: falla corta que se recupera dentro de la gracia. La mascara
// efectiva queda intacta y no se abre corte, pero queda anotado.
func TestSimpleMicrocut(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)

	eff, _ := m.Step(t0, failureMask(1), false)
	if eff[0] != 0b111 {
		t.Fatalf("dentro de la gracia la mascara efectiva queda intacta, hubo %b", eff[0])
	}
	eff, ev := m.Step(t0.Add(2*time.Second), allGood(), false)
	if eff[0] != 0b111 {
		t.Fatalf("recuperado: %b", eff[0])
	}
	if len(ev) != 1 || ev[0].Kind != Microcut {
		t.Fatalf("se esperaba un microcorte anotado, hubo %+v", ev)
	}
	if m.Microcuts() != 1 {
		t.Fatalf("contador de microcortes: %d", m.Microcuts())
	}
	if ev[0].Vars[0] != "b" {
		t.Fatalf("la variable afectada era b, hubo %v", ev[0].Vars)
	}
}

// Si la falla supera la gracia, se abre corte con inicio RETROACTIVO al momento
// en que empezo a fallar, no a cuando vencio la gracia.
func TestEscalatesToRetroactiveOutage(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)

	m.Step(t0, failureMask(1), false)
	eff, ev := m.Step(t0.Add(6*time.Second), failureMask(1), false)
	if eff[0]&0b010 != 0 {
		t.Fatalf("pasada la gracia el bit tiene que caer, mascara %b", eff[0])
	}
	if len(ev) != 1 || ev[0].Kind != OutageOpened {
		t.Fatalf("se esperaba apertura de corte, hubo %+v", ev)
	}
	if !ev[0].Start.Equal(t0) {
		t.Fatalf("el inicio tiene que ser retroactivo a %v, fue %v", t0, ev[0].Start)
	}
}

// Si el episodio escala a corte real, NO se anota ademas como microcorte.
func TestEscalationDoesNotCountAsMicrocut(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)
	m.Step(t0, failureMask(1), false)
	m.Step(t0.Add(6*time.Second), failureMask(1), false)
	m.Step(t0.Add(7*time.Second), allGood(), false)
	if m.Microcuts() != 0 {
		t.Fatalf("una escalada a corte no es microcorte, contador: %d", m.Microcuts())
	}
}

func TestOutageClosesOnRecovery(t *testing.T) {
	m := NewMachine(varNames, 0)
	t0 := time.Unix(1755000000, 0)
	m.Step(t0, failureMask(0), false)
	_, ev := m.Step(t0.Add(time.Second), allGood(), false)
	if len(ev) != 1 || ev[0].Kind != OutageClosed {
		t.Fatalf("se esperaba cierre de corte, hubo %+v", ev)
	}
}

func TestTotalVsPartialOutage(t *testing.T) {
	m := NewMachine(varNames, 0)
	t0 := time.Unix(1755000000, 0)
	_, ev := m.Step(t0, failureMask(0, 1, 2), false)
	if ev[0].Kind != OutageOpened {
		t.Fatalf("evento: %+v", ev[0])
	}
	if len(ev[0].Vars) != 3 {
		t.Fatalf("un corte total afecta a las 3 variables, hubo %v", ev[0].Vars)
	}
}

func TestMicrocutMultiVariable(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)
	m.Step(t0, failureMask(0), false)
	m.Step(t0.Add(time.Second), failureMask(1), false)
	_, ev := m.Step(t0.Add(2*time.Second), allGood(), false)
	if len(ev) != 1 || ev[0].Kind != Microcut {
		t.Fatalf("se esperaba un microcorte, hubo %+v", ev)
	}
	if len(ev[0].Vars) != 2 {
		t.Fatalf("el microcorte acumula las dos variables, hubo %v", ev[0].Vars)
	}
}

func TestZeroGraceDisablesMicrocuts(t *testing.T) {
	m := NewMachine(varNames, 0)
	t0 := time.Unix(1755000000, 0)
	eff, ev := m.Step(t0, failureMask(1), false)
	if eff[0]&0b010 != 0 {
		t.Fatal("con gracia 0 el bit cae en el mismo ciclo")
	}
	if len(ev) != 1 || ev[0].Kind != OutageOpened {
		t.Fatalf("con gracia 0 se abre corte directo, hubo %+v", ev)
	}
}

// Reproduce el hallazgo del revisor: b falla y se recupera dentro de la
// gracia, despues c falla y escala a corte real. La evidencia de b no se
// puede perder solo porque comparte acumulador con c.
func TestMicrocutRescuedWhenAnotherVariableEscalates(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)

	m.Step(t0, failureMask(1), false)                               // falla b
	m.Step(t0.Add(2*time.Second), failureMask(2), false)            // b se recupera, falla c
	eff, ev := m.Step(t0.Add(8*time.Second), failureMask(2), false) // c supera la gracia

	if eff[0]&0b100 != 0 {
		t.Fatalf("c tiene que caer de la mascara efectiva, hubo %b", eff[0])
	}
	if len(ev) != 2 {
		t.Fatalf("se esperaban dos eventos (microcorte rescatado + apertura), hubo %+v", ev)
	}
	if ev[0].Kind != Microcut || len(ev[0].Vars) != 1 || ev[0].Vars[0] != "b" {
		t.Fatalf("se esperaba el microcorte de b primero, hubo %+v", ev[0])
	}
	if !ev[0].Start.Equal(t0) {
		t.Fatalf("el microcorte rescatado arranca en microSince (%v), fue %v", t0, ev[0].Start)
	}
	if ev[1].Kind != OutageOpened || len(ev[1].Vars) != 1 || ev[1].Vars[0] != "c" {
		t.Fatalf("se esperaba la apertura de corte de c despues, hubo %+v", ev[1])
	}
	if m.Microcuts() != 1 {
		t.Fatalf("contador de microcortes: %d", m.Microcuts())
	}

	_, ev = m.Step(t0.Add(9*time.Second), allGood(), false)
	if len(ev) != 1 || ev[0].Kind != OutageClosed {
		t.Fatalf("se esperaba el cierre del corte de c, hubo %+v", ev)
	}
	if m.Microcuts() != 1 {
		t.Fatalf("el cierre del corte no debe sumar otro microcorte: %d", m.Microcuts())
	}
}

// Variante con varias variables rescatadas y una sola escalando.
func TestMicrocutRescuesMultipleVariablesWhenOneEscalates(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)

	m.Step(t0, failureMask(0), false)                             // falla a
	m.Step(t0.Add(1*time.Second), failureMask(1), false)          // a se recupera, falla b
	m.Step(t0.Add(2*time.Second), failureMask(2), false)          // b se recupera, falla c
	_, ev := m.Step(t0.Add(8*time.Second), failureMask(2), false) // c supera la gracia

	if len(ev) != 2 || ev[0].Kind != Microcut {
		t.Fatalf("se esperaba el microcorte rescatado antes de la apertura, hubo %+v", ev)
	}
	if len(ev[0].Vars) != 2 || ev[0].Vars[0] != "a" || ev[0].Vars[1] != "b" {
		t.Fatalf("se esperaba rescatar a y b, en ese orden, hubo %v", ev[0].Vars)
	}
	if ev[1].Kind != OutageOpened || len(ev[1].Vars) != 1 || ev[1].Vars[0] != "c" {
		t.Fatalf("se esperaba la apertura de corte de c, hubo %+v", ev[1])
	}
	if m.Microcuts() != 1 {
		t.Fatalf("contador de microcortes: %d", m.Microcuts())
	}
}

// Los ocho tests originales tienen que seguir pasando sin tocarlos, en
// especial este: si TODAS las variables acumuladas son las que escalan, no
// se rescata nada (ya lo cubre el corte retroactivo).
func TestNoRescueWhenAccumulatorIsEntirelyTheEscalatingOutage(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)
	m.Step(t0, failureMask(1), false)
	_, ev := m.Step(t0.Add(6*time.Second), failureMask(1), false)
	if len(ev) != 1 || ev[0].Kind != OutageOpened {
		t.Fatalf("no hay nada que rescatar, se esperaba solo la apertura, hubo %+v", ev)
	}
	if m.Microcuts() != 0 {
		t.Fatalf("contador de microcortes: %d", m.Microcuts())
	}
}

// --- Hallazgo Important de la revision: la gracia no puede enmascarar la
// caida del enlace entero. Son dos reglas independientes (ver state.go):
// (1) un ciclo con unreachable=true nunca pasa por la gracia, sea cual sea
// el estado previo, y (2) sin ninguna lectura buena todavia (de cualquier
// variable, en cualquier ciclo hasta el actual) la gracia tampoco aplica,
// aunque unreachable venga en false -- por ejemplo un equipo conectado cuyas
// lecturas fallan todas por excepcion Modbus desde el primer ciclo. ---

// Repro exacto del hallazgo: equipo inalcanzable con gracia configurada.
// Sin el fix, la mascara cruda en cero entra en la gracia como si cada
// variable hubiese fallado por separado y el primer ciclo publica "todo OK".
func TestUnreachableCycleBypassesGrace(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)
	eff, ev := m.Step(t0, failureMask(0, 1, 2), true) // equipo inalcanzable: mascara cruda en cero
	if eff[0] != 0 {
		t.Fatalf("un ciclo con el equipo inalcanzable no puede pasar por la gracia, mascara %03b", eff[0])
	}
	if len(ev) != 1 || ev[0].Kind != OutageOpened || !ev[0].Total {
		t.Fatalf("se esperaba la apertura inmediata de un corte total, hubo %+v", ev)
	}
}

// Aunque el poller no haya marcado el ciclo inalcanzable (la conexion esta
// sana), sin ningun valor bueno retenido todavia "seguir publicando el
// ultimo valor" no significa nada: el store no tiene mas que el cero
// inicial para publicar.
func TestGraceDoesNotApplyBeforeFirstGoodReading(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)
	eff, ev := m.Step(t0, failureMask(0, 1, 2), false)
	if eff[0] != 0 {
		t.Fatalf("sin ninguna lectura buena previa la gracia no tiene que aplicar, mascara %03b", eff[0])
	}
	if len(ev) != 1 || ev[0].Kind != OutageOpened {
		t.Fatalf("se esperaba apertura de corte inmediata, hubo %+v", ev)
	}
}

// Una vez que el equipo probo que puede dar datos buenos (aunque sea de otra
// variable, en el mismo ciclo o antes), la gracia vuelve a aplicar normal
// para una falla nueva: es el comportamiento de siempre, el que protegen los
// tests de microcortes de mas arriba.
func TestGraceStillAppliesOnceAnyVariableSucceeded(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)
	m.Step(t0, allGood(), false) // primer ciclo, todo bien: ya hay valor bueno retenido
	eff, _ := m.Step(t0.Add(time.Second), failureMask(1), false)
	if eff[0] != 0b111 {
		t.Fatalf("con un ciclo bueno previo la gracia tiene que aplicar normal, mascara %03b", eff[0])
	}
}

// La gracia tambien tiene que activarse con un dato bueno de OTRA variable
// en el MISMO ciclo (no hace falta un ciclo previo entero): es el caso de
// TestSimpleMicrocut de mas arriba, pero puesto en evidencia explicitamente
// contra la regla nueva para que quede claro que no se rompio.
func TestGraceAppliesWhenAnotherVariableSucceedsSameCycle(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)
	eff, _ := m.Step(t0, failureMask(1), false) // a y c bien, b falla, todo en el mismo ciclo
	if eff[0] != 0b111 {
		t.Fatalf("b tiene que quedar cubierta por la gracia (a y c dieron dato bueno este mismo ciclo), mascara %03b", eff[0])
	}
}
