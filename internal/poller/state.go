// Package poller implementa el ciclo de poleo y la logica de cortes.
package poller

import "time"

type EventKind string

const (
	OutageOpened  EventKind = "corte_abierto"
	OutageUpdated EventKind = "corte_actualizado"
	OutageClosed  EventKind = "corte_cerrado"
	Microcut      EventKind = "microcorte"
)

// Event es algo que la historia tiene que registrar.
type Event struct {
	Kind   EventKind
	Start  time.Time
	End    time.Time
	Vars   []string
	Cycles int
	Total  bool
}

// Machine decide, a partir de la mascara cruda de cada ciclo, cual es la
// mascara efectiva que se publica y que eventos se registran.
//
// No hace I/O: recibe el timestamp y la mascara, devuelve decisiones. Es lo que
// permite testear toda la logica de cortes con secuencias sinteticas.
type Machine struct {
	names []string
	grace time.Duration

	failSince []time.Time // por variable, cuando empezo a fallar (cero = no falla)
	// everGood: hubo alguna lectura buena, de cualquier variable, en algun
	// ciclo hasta ahora (incluido el que se esta procesando). Una vez en
	// true queda pegado -- si el equipo ya probo que puede dar datos
	// buenos, una falla nueva de cualquier variable vuelve a la gracia de
	// siempre. Antes de la primera lectura buena, "seguir publicando el
	// ultimo valor" no significa nada (no hay ningun valor retenido: el
	// store todavia tiene el cero inicial), asi que la gracia no puede
	// aplicar por mas que el grace configurado sea generoso.
	everGood     bool
	inOutage     bool
	outageVars   map[string]bool
	outageCycles int

	microSince  time.Time
	microVars   map[string]bool
	microCycles int
	prevRawBad  bool

	microcuts int
}

func NewMachine(names []string, grace time.Duration) *Machine {
	return &Machine{
		names:      names,
		grace:      grace,
		failSince:  make([]time.Time, len(names)),
		outageVars: map[string]bool{},
		microVars:  map[string]bool{},
	}
}

func (m *Machine) Microcuts() int { return m.microcuts }

func (m *Machine) bit(mask []uint16, i int) bool {
	if i/16 >= len(mask) {
		return false
	}
	return mask[i/16]&(1<<(i%16)) != 0
}

func (m *Machine) allOK(mask []uint16) bool {
	for i := range m.names {
		if !m.bit(mask, i) {
			return false
		}
	}
	return true
}

// anyGood dice si al menos una variable esta OK en mask. Es el complemento de
// allOK: alcanza con que UNA variable haya dado un dato bueno para que "hubo
// una lectura buena este ciclo" sea cierto.
func (m *Machine) anyGood(mask []uint16) bool {
	for i := range m.names {
		if m.bit(mask, i) {
			return true
		}
	}
	return false
}

// Step procesa un ciclo. Devuelve la mascara efectiva a publicar y los
// eventos. unreachable distingue "el equipo entero no respondio este ciclo"
// (enlace caido, o nunca se pudo conectar) de "una o mas variables fallaron
// puntualmente" -- son la misma senal que ya distingue internal/mbtcp
// (LinkDown vs SlaveError), propagada hasta aca porque es la maquina de
// estados la que decide si la gracia aplica.
func (m *Machine) Step(ts time.Time, raw []uint16, unreachable bool) ([]uint16, []Event) {
	n := len(m.names)
	eff := make([]uint16, (n+15)/16)
	var failedNow []string

	// Ver el comentario de Machine.everGood: se actualiza ANTES del loop de
	// gracia (no despues) para que, si en ESTE mismo ciclo alguna variable
	// dio un dato bueno mientras otra fallaba, esa otra variable ya pueda
	// beneficiarse de la gracia -- es el caso normal de un microcorte de una
	// sola variable, con las demas respondiendo bien en el mismo ciclo.
	// Nunca se marca en base a un ciclo inalcanzable: ahi raw ya viene en
	// cero (ningun bit puede estar prendido), pero igual se excluye
	// explicitamente para que la intencion quede clara sin depender de esa
	// coincidencia.
	if !unreachable && !m.everGood && m.anyGood(raw) {
		m.everGood = true
	}

	for i := range m.names {
		if m.bit(raw, i) {
			m.failSince[i] = time.Time{}
			eff[i/16] |= 1 << (i % 16)
			continue
		}
		if m.failSince[i].IsZero() {
			m.failSince[i] = ts
		}
		// La gracia ("seguir publicando el ultimo valor bueno") nunca aplica
		// en dos casos: (1) un ciclo con el equipo entero inalcanzable --
		// esta pensada para microcortes por variable, no para cubrir la
		// caida del enlace completo -- y (2) antes de la primera lectura
		// buena de CUALQUIER variable del equipo, porque sin un valor
		// retenido "seguir publicando el ultimo valor" no significa nada (el
		// store todavia tiene el cero inicial para esa variable).
		if !unreachable && m.everGood && m.grace > 0 && ts.Sub(m.failSince[i]) <= m.grace {
			eff[i/16] |= 1 << (i % 16)
		} else {
			failedNow = append(failedNow, m.names[i])
		}
	}

	var events []Event
	rawBad := !m.allOK(raw)

	// Acumulador de microcorte: episodios de falla cruda que todavia no
	// escalaron a corte real.
	if rawBad && !m.inOutage {
		if m.microSince.IsZero() {
			m.microSince = ts
		}
		for i := range m.names {
			if !m.bit(raw, i) {
				m.microVars[m.names[i]] = true
			}
		}
		m.microCycles++
	}
	recovered := !rawBad && m.prevRawBad && !m.inOutage
	m.prevRawBad = rawBad

	switch {
	case len(failedNow) > 0:
		if !m.inOutage {
			// Inicio retroactivo: cuando empezo a fallar, no cuando vencio la gracia.
			start := ts
			for i := range m.names {
				if !m.failSince[i].IsZero() && m.failSince[i].Before(start) {
					start = m.failSince[i]
				}
			}
			m.inOutage = true
			m.outageCycles = 1
			m.outageVars = map[string]bool{}
			for _, v := range failedNow {
				m.outageVars[v] = true
			}

			// Rescate: el acumulador de microcorte puede traer variables que
			// ya se habian recuperado (su bit esta bien de nuevo) y que no
			// forman parte del corte que se abre ahora. Si se descartaran
			// junto con el resto del acumulador esa evidencia se perderia
			// sin dejar rastro. Si en cambio TODO lo acumulado es la
			// variable que escala, no hay nada que rescatar: eso ya lo
			// cubre el corte retroactivo (caso de TestEscalationDoesNotCountAsMicrocut).
			var rescued []string
			for i, name := range m.names {
				if m.microVars[name] && !m.outageVars[name] && m.failSince[i].IsZero() {
					rescued = append(rescued, name)
				}
			}
			if len(rescued) > 0 {
				m.microcuts++
				events = append(events, Event{
					Kind: Microcut, Start: m.microSince, End: ts,
					Vars: rescued, Cycles: m.microCycles,
				})
			}

			// El microcorte rescatado (si lo hay) se emite ANTES que la
			// apertura del corte: microSince marca el primer ciclo de esta
			// racha de fallas (de cualquier variable), asi que siempre es
			// anterior o igual al inicio retroactivo del corte recien
			// calculado. Devolverlos en ese orden hace que la secuencia de
			// eventos se lea en el mismo orden en que ocurrieron los hechos.
			events = append(events, Event{
				Kind: OutageOpened, Start: start, Vars: m.ordered(m.outageVars),
				Cycles: 1, Total: len(failedNow) == len(m.names),
			})
			// El episodio escalo: ya no es microcorte.
			m.resetMicro()
		} else {
			for _, v := range failedNow {
				m.outageVars[v] = true
			}
			m.outageCycles++
			events = append(events, Event{
				Kind: OutageUpdated, Vars: m.ordered(m.outageVars),
				Cycles: m.outageCycles, Total: len(failedNow) == len(m.names),
			})
		}
	case m.inOutage:
		m.inOutage = false
		events = append(events, Event{Kind: OutageClosed, End: ts, Cycles: m.outageCycles})
		m.resetMicro()
	case recovered && !m.microSince.IsZero():
		m.microcuts++
		events = append(events, Event{
			Kind: Microcut, Start: m.microSince, End: ts,
			Vars: m.ordered(m.microVars), Cycles: m.microCycles,
		})
		m.resetMicro()
	}
	return eff, events
}

func (m *Machine) resetMicro() {
	m.microSince = time.Time{}
	m.microVars = map[string]bool{}
	m.microCycles = 0
}

// ordered devuelve los nombres en el orden de declaracion del equipo, para que
// el registro de cortes sea estable y comparable entre corridas.
func (m *Machine) ordered(set map[string]bool) []string {
	var out []string
	for _, n := range m.names {
		if set[n] {
			out = append(out, n)
		}
	}
	return out
}
