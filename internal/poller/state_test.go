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
	eff, ev := m.Step(t0, allGood())
	if eff[0] != 0b111 || len(ev) != 0 {
		t.Fatalf("eff=%b eventos=%d", eff[0], len(ev))
	}
}

// Microcorte: falla corta que se recupera dentro de la gracia. La mascara
// efectiva queda intacta y no se abre corte, pero queda anotado.
func TestSimpleMicrocut(t *testing.T) {
	m := NewMachine(varNames, 5*time.Second)
	t0 := time.Unix(1755000000, 0)

	eff, _ := m.Step(t0, failureMask(1))
	if eff[0] != 0b111 {
		t.Fatalf("dentro de la gracia la mascara efectiva queda intacta, hubo %b", eff[0])
	}
	eff, ev := m.Step(t0.Add(2*time.Second), allGood())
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

	m.Step(t0, failureMask(1))
	eff, ev := m.Step(t0.Add(6*time.Second), failureMask(1))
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
	m.Step(t0, failureMask(1))
	m.Step(t0.Add(6*time.Second), failureMask(1))
	m.Step(t0.Add(7*time.Second), allGood())
	if m.Microcuts() != 0 {
		t.Fatalf("una escalada a corte no es microcorte, contador: %d", m.Microcuts())
	}
}

func TestOutageClosesOnRecovery(t *testing.T) {
	m := NewMachine(varNames, 0)
	t0 := time.Unix(1755000000, 0)
	m.Step(t0, failureMask(0))
	_, ev := m.Step(t0.Add(time.Second), allGood())
	if len(ev) != 1 || ev[0].Kind != OutageClosed {
		t.Fatalf("se esperaba cierre de corte, hubo %+v", ev)
	}
}

func TestTotalVsPartialOutage(t *testing.T) {
	m := NewMachine(varNames, 0)
	t0 := time.Unix(1755000000, 0)
	_, ev := m.Step(t0, failureMask(0, 1, 2))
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
	m.Step(t0, failureMask(0))
	m.Step(t0.Add(time.Second), failureMask(1))
	_, ev := m.Step(t0.Add(2*time.Second), allGood())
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
	eff, ev := m.Step(t0, failureMask(1))
	if eff[0]&0b010 != 0 {
		t.Fatal("con gracia 0 el bit cae en el mismo ciclo")
	}
	if len(ev) != 1 || ev[0].Kind != OutageOpened {
		t.Fatalf("con gracia 0 se abre corte directo, hubo %+v", ev)
	}
}
