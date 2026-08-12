package poller

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
	"github.com/juanandresdavila/modbus-mapper/internal/mbtcp"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
)

type Stats struct {
	Cycles       int
	FullOK       int
	Reconnects   int
	ConnectFails int
	Microcuts    int
}

// History es la persistencia que el poller necesita: latido, eventos de
// corte, evidencia de fallas y deteccion de hueco al arrancar.
//
// La declara el poller, que es quien la consume, en vez de importar el tipo
// concreto internal/history.DB -- lo idiomatico en Go, y ademas la unica
// salida sin ciclo de imports: internal/history ya importa este paquete
// porque RecordEvent recibe un poller.Event, asi que si poller importara a su
// vez internal/history se formaria un ciclo que Go rechaza. history.DB
// satisface esta interfaz sin declararlo (la resolucion es estructural), y
// de yapa el poller queda testeable con una implementacion falsa, sin tocar
// SQLite ni archivos temporales en estos tests.
type History interface {
	Heartbeat(dev string, ts time.Time, cycle uint16) error
	RecordEvent(dev string, ev Event) error
	RecordEvidence(dev string, ts time.Time, cycle uint16, mask []uint16, values map[string]float64) error
	DetectGap(dev string, now time.Time, threshold time.Duration) error
}

type Poller struct {
	dev    *device.Device
	store  *store.Store
	db     History
	m      *Machine
	blocks []device.Block

	mu    sync.Mutex
	stats Stats

	conn        mbtcp.Conn
	lastGood    time.Time
	backoff     time.Duration
	connTimes   []time.Time // para conexiones_por_minuto_max
	cycle       uint16
	witnessDone bool
}

func New(d *device.Device, st *store.Store, db History) *Poller {
	names := make([]string, len(d.Variables))
	for i, v := range d.Variables {
		names[i] = v.Name
	}
	return &Poller{
		dev:    d,
		store:  st,
		db:     db,
		m:      NewMachine(names, d.Poll.Grace),
		blocks: device.GroupBlocks(d.Variables, d.ProtocolOffset, 125),
	}
}

// Stats devuelve una foto de las estadisticas acumuladas. Solo toca p.stats,
// que es lo unico compartido entre la goroutine de poleo y quien llama a
// Stats(); todo lo demas (incluida la Machine) es propiedad exclusiva de la
// goroutine de Run y nunca se lee desde afuera sin pasar antes por aca.
func (p *Poller) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

func (p *Poller) Run(ctx context.Context) {
	if p.db != nil {
		threshold := 3 * p.dev.Poll.Interval
		if threshold < 15*time.Second {
			threshold = 15 * time.Second
		}
		if err := p.db.DetectGap(p.dev.Name, time.Now(), threshold); err != nil {
			slog.Error("no se pudo detectar el hueco de arranque", "equipo", p.dev.Name, "err", err)
		}
	}
	p.lastGood = time.Now()

	tick := time.NewTicker(p.dev.Poll.Interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			p.closeConn()
			return
		case <-tick.C:
			p.oneCycle()
		}
	}
}

// oneCycle nunca puede entrar en panico hacia arriba: si esta goroutine
// muriera, el proceso seguiria vivo publicando el ultimo valor bueno para
// siempre — exactamente el bug que motivo esta reescritura.
func (p *Poller) oneCycle() {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("panico en el ciclo de poleo, se continua", "equipo", p.dev.Name, "panico", r)
		}
	}()

	ts := time.Now()
	values, raw, unreachable := p.poll()

	eff, events := p.m.Step(ts, raw)
	p.cycle++

	st := store.StatusOK
	switch {
	case unreachable:
		st = store.StatusUnreachable
	case allZero(eff, len(p.dev.Variables)):
		st = store.StatusTotal
	case !allOnes(eff, len(p.dev.Variables)):
		st = store.StatusPartial
	}

	p.mu.Lock()
	p.stats.Cycles++
	if allOnes(raw, len(p.dev.Variables)) {
		p.stats.FullOK++
	}
	// Microcuts se copia aca, bajo el mismo lock que el resto de las
	// estadisticas, en vez de leerse desde Stats() llamando a p.m.Microcuts()
	// directamente. p.m es propiedad exclusiva de esta goroutine (la unica
	// que la toca, via Step): leerla desde Stats(), que puede llamarse desde
	// otra goroutine en cualquier momento, es una carrera de datos real que
	// -race detecta.
	p.stats.Microcuts = p.m.Microcuts()
	p.mu.Unlock()

	p.store.Update(p.dev.Name, values, eff, p.cycle, ts.Unix(), st)

	if p.db != nil {
		if err := p.db.Heartbeat(p.dev.Name, ts, p.cycle); err != nil {
			slog.Error("fallo el latido", "equipo", p.dev.Name, "err", err)
		}
		if !allOnes(raw, len(p.dev.Variables)) {
			if err := p.db.RecordEvidence(p.dev.Name, ts, p.cycle, raw, values); err != nil {
				slog.Error("fallo guardando evidencia", "equipo", p.dev.Name, "err", err)
			}
		}
		for _, ev := range events {
			if err := p.db.RecordEvent(p.dev.Name, ev); err != nil {
				slog.Error("fallo registrando el evento", "equipo", p.dev.Name, "err", err)
			}
		}
	}
	for _, ev := range events {
		switch ev.Kind {
		case OutageOpened:
			slog.Warn("CORTE iniciado", "equipo", p.dev.Name, "variables", ev.Vars, "desde", ev.Start)
		case OutageClosed:
			slog.Warn("CORTE terminado", "equipo", p.dev.Name)
		case Microcut:
			slog.Info("microcorte absorbido", "equipo", p.dev.Name, "variables", ev.Vars)
		}
	}
}

// poll hace un intento de poleo. Devuelve los valores leidos, la mascara cruda,
// y si el equipo resulto inalcanzable.
func (p *Poller) poll() (map[string]float64, []uint16, bool) {
	n := len(p.dev.Variables)
	raw := make([]uint16, (n+15)/16)
	values := map[string]float64{}

	if p.conn == nil {
		if !p.connect() {
			return values, raw, true
		}
	}
	for _, b := range p.blocks {
		unit := b.Unit
		if unit == 0 {
			unit = p.dev.Publish.Unit
		}
		data, err := p.conn.Read(b.FC, unit, b.Addr, b.Count)
		if err != nil {
			if mbtcp.IsLinkDown(err) {
				// Enlace caido: se aborta el ciclo entero y se cierra el
				// socket a mano para reconectar en el ciclo siguiente. Sin
				// esto, el cliente se queda creyendo que el socket vive (el
				// gotcha que motivo esta reescritura).
				slog.Warn("enlace caido, se aborta el ciclo", "equipo", p.dev.Name, "err", err)
				p.resetConn("enlace caido")
				return values, make([]uint16, len(raw)), true
			}
			// Excepcion de una lectura: baja el bit y el ciclo sigue.
			slog.Debug("lectura fallada", "equipo", p.dev.Name, "addr", b.Addr, "err", err)
			continue
		}
		p.decodeBlock(b, data, values, raw)
	}
	if len(values) > 0 {
		p.lastGood = time.Now()
	}
	p.checkWatchdog()
	return values, raw, false
}

func (p *Poller) decodeBlock(b device.Block, data []byte, values map[string]float64, raw []uint16) {
	for _, idx := range b.Vars {
		v := p.dev.Variables[idx]
		addr := int(v.Addr) + p.dev.ProtocolOffset
		var val float64
		var err error
		if v.FC == 1 || v.FC == 2 {
			bitIdx := addr - int(b.Addr)
			if bitIdx/8 >= len(data) {
				continue
			}
			bit := byte(0)
			if data[bitIdx/8]&(1<<(bitIdx%8)) != 0 {
				bit = 1
			}
			val, err = device.Decode(v.Type, v.Order, []byte{bit}, v.Scale)
		} else {
			off := (addr - int(b.Addr)) * 2
			nbytes := v.Type.Registers() * 2
			if off < 0 || off+nbytes > len(data) {
				continue
			}
			val, err = device.Decode(v.Type, v.Order, data[off:off+nbytes], v.Scale)
		}
		if err != nil {
			slog.Warn("no se pudo decodificar", "equipo", p.dev.Name, "variable", v.Name, "err", err)
			continue
		}
		if v.Witness != nil && !p.witnessDone {
			if val < v.Witness.Min || val > v.Witness.Max {
				slog.Error("VARIABLE TESTIGO FUERA DE RANGO: revisar offset_protocolo",
					"equipo", p.dev.Name, "variable", v.Name, "valor", val,
					"esperado", []float64{v.Witness.Min, v.Witness.Max})
				continue // no se publica un valor que sabemos mal
			}
			slog.Info("variable testigo verificada", "equipo", p.dev.Name, "variable", v.Name, "valor", val)
		}
		values[v.Name] = val
		raw[idx/16] |= 1 << (idx % 16)
	}
	p.witnessDone = true
}

// connect abre la conexion respetando el limite de conexiones por minuto. Hay
// equipos que no toleran el churn de conexiones: abrir y cerrar sin descanso
// puede dejarlos rechazando Modbus un buen rato.
func (p *Poller) connect() bool {
	now := time.Now()
	if max := p.dev.Conn.MaxConnsPerMinute; max > 0 {
		var recent []time.Time
		for _, t := range p.connTimes {
			if now.Sub(t) < time.Minute {
				recent = append(recent, t)
			}
		}
		p.connTimes = recent
		if len(recent) >= max {
			slog.Debug("se posterga la reconexion por el limite por minuto",
				"equipo", p.dev.Name, "max", max)
			return false
		}
	}
	c, err := mbtcp.Dial(p.dev.Addr(), p.dev.Conn.Timeout)
	p.connTimes = append(p.connTimes, now)
	if err != nil {
		p.mu.Lock()
		p.stats.ConnectFails++
		p.mu.Unlock()
		slog.Error("no conecta", "equipo", p.dev.Name, "addr", p.dev.Addr(), "err", err)
		if p.backoff == 0 {
			p.backoff = p.dev.Conn.BackoffInitial
		} else if p.backoff < p.dev.Conn.BackoffMax {
			p.backoff *= 2
		}
		return false
	}
	p.backoff = 0
	p.conn = c
	slog.Info("conectado", "equipo", p.dev.Name, "addr", p.dev.Addr())
	return true
}

func (p *Poller) resetConn(motivo string) {
	p.closeConn()
	p.mu.Lock()
	p.stats.Reconnects++
	p.mu.Unlock()
	slog.Warn("se recrea la conexion", "equipo", p.dev.Name, "motivo", motivo)
}

func (p *Poller) closeConn() {
	if p.conn != nil {
		p.conn.Close()
		p.conn = nil
	}
}

// checkWatchdog recrea el cliente entero si paso demasiado sin ninguna lectura
// buena. Es la red por si aparece otra forma de socket zombi.
func (p *Poller) checkWatchdog() {
	if p.dev.Poll.Watchdog <= 0 {
		return
	}
	if time.Since(p.lastGood) > p.dev.Poll.Watchdog {
		p.resetConn("watchdog")
		p.lastGood = time.Now()
	}
}

func allOnes(mask []uint16, n int) bool {
	for i := 0; i < n; i++ {
		if i/16 >= len(mask) || mask[i/16]&(1<<(i%16)) == 0 {
			return false
		}
	}
	return true
}

func allZero(mask []uint16, n int) bool {
	for i := 0; i < n; i++ {
		if i/16 < len(mask) && mask[i/16]&(1<<(i%16)) != 0 {
			return false
		}
	}
	return true
}
