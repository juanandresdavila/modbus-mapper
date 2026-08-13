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
	nextAttempt time.Time   // en cero: sin postergacion, se puede intentar ya
	connTimes   []time.Time // para conexiones_por_minuto_max
	cycle       uint16

	// witnessBad cuenta, por variable testigo, cuantos ciclos CONSECUTIVOS
	// lleva fuera de rango. Solo se usa para throttlear el log (ver
	// decodeBlock); el rechazo del valor en si no depende de esto, es
	// incondicional todos los ciclos.
	witnessBad map[string]int
}

// witnessLogEvery es cada cuantos ciclos se repite el log de una testigo que
// sigue fuera de rango, despues del primero (la transicion). Sin esto, un
// offset mal configurado que nunca se corrige emite una linea de log por
// ciclo para siempre -- a 1 poleo/s, unas 86000 lineas por dia por variable.
const witnessLogEvery = 60

func New(d *device.Device, st *store.Store, db History) *Poller {
	names := make([]string, len(d.Variables))
	for i, v := range d.Variables {
		names[i] = v.Name
	}
	return &Poller{
		dev:        d,
		store:      st,
		db:         db,
		m:          NewMachine(names, d.Poll.Grace),
		blocks:     device.GroupBlocks(d, 125),
		witnessBad: map[string]int{},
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
// siempre — exactamente el bug que motivo esta reescritura. Por la misma
// razon, un panico recuperado a mitad de ciclo tampoco puede dejar el store
// tal cual estaba (que puede ser OK del ultimo ciclo bueno): ver
// markUnreliable.
func (p *Poller) oneCycle() {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("panico en el ciclo de poleo, se continua", "equipo", p.dev.Name, "panico", r)
			p.markUnreliable()
		}
	}()

	ts := time.Now()

	// p.cycle y Cycles se cuentan aca, antes de tocar la red o decodificar
	// nada: son la señal de "el poleo sigue vivo" (Stats().Cycles, ya
	// usada por TestCycleKeepsAdvancingWhileDeviceIsDown), y tienen que
	// avanzar aunque el resto del ciclo entre en panico. Si se calcularan
	// mas abajo, un panico deterministico los dejaria congelados para
	// siempre igual que el estado del store.
	p.cycle++
	p.mu.Lock()
	p.stats.Cycles++
	p.mu.Unlock()

	values, raw, unreachable := p.poll()
	eff, events := p.m.Step(ts, raw, unreachable)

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

// markUnreliable publica el equipo como no confiable tras un panico
// recuperado a mitad de ciclo. Sin esto, un panico que ocurra antes de
// llegar a p.store.Update (por ejemplo en poll, en Machine.Step, o en el
// propio Update) deja el store con el estado y la mascara del ultimo ciclo
// bueno -- que puede ser OK -- publicados para siempre si el panico es
// deterministico y se repite cada ciclo. Es el mismo efecto del socket
// muerto que motivo esta reescritura, solo que disparado por un bug de
// codigo en vez de un enlace caido; "hoy no hay ningun camino alcanzable"
// no es garantia de que seguira sin haberlo.
//
// La mascara va en cero pero con el largo correcto para la cantidad de
// variables del equipo: una mascara de largo incorrecto hace que
// store.Update descarte el ciclo entero por su cuenta (ver store.go), asi
// que hay que respetar ese contrato tambien en el camino de panico.
func (p *Poller) markUnreliable() {
	mask := make([]uint16, (len(p.dev.Variables)+15)/16)
	p.store.Update(p.dev.Name, nil, mask, p.cycle, time.Now().Unix(), store.StatusUnreachable)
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
		// b.Unit ya viene resuelto: internal/config.LoadDevice reemplaza el 0
		// (esclavo omitido en el YAML) por el unit del equipo una sola vez,
		// al cargar la configuracion -- antes de que GroupBlocks agrupe. Si
		// esto resolviera el default aca, GroupBlocks ya habria agrupado con
		// el valor crudo (0 para las variables que lo omiten) y una variable
		// con unit omitido nunca terminaria en el mismo bloque que otra del
		// mismo esclavo declarada explicita, duplicando transacciones Modbus
		// contra el mismo equipo.
		data, err := p.conn.Read(b.FC, b.Unit, b.Addr, b.Count)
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
	if p.witnessBad == nil {
		// Defensivo: New() ya lo inicializa, pero algunos tests de caja
		// blanca arman un *Poller a mano sin pasar por New().
		p.witnessBad = map[string]int{}
	}
	for _, idx := range b.Vars {
		v := p.dev.Variables[idx]
		addr := int(v.Addr) + p.dev.OffsetFor(v)
		var val float64
		var err error
		if v.FC == 1 || v.FC == 2 {
			bitIdx := addr - int(b.Addr)
			// Misma defensa que la rama de holding registers de abajo: sin
			// el chequeo de negativo, un bitIdx<0 no cae en la guarda de
			// arriba (la division entera trunca hacia cero) y llega a
			// data[bitIdx/8] con un indice valido pero equivocado, o a
			// bitIdx%8 negativo -- que hace panicar el shift de mas abajo
			// ("negative shift amount"). No hay equipo de ejemplo hoy que
			// lo dispare, pero la rama de holding ya se cuida de esto y
			// esta no tiene por que quedar mas debil.
			if bitIdx < 0 || bitIdx/8 >= len(data) {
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
		// El chequeo de testigo es una condicion por variable testigo y por
		// ciclo, no por bloque ni "una vez en la vida del poller": se repite
		// cada vez que esa variable se decodifica, sin ningun flag de por
		// medio. Un flag "ya verificada" (el bug original, y una version
		// intermedia que se descarto: marcar solo la primera vez) puede
		// apagar la proteccion antes de tiempo -- por bloque en el bug
		// original, o para siempre despues de la primera lectura en la
		// version descartada -- justo la que mas hace falta si el offset
		// esta mal. El testigo es la unica salvaguarda contra un
		// offset_protocolo mal configurado: mientras el valor siga fuera de
		// rango, se sigue rechazando SIEMPRE, todos los ciclos, sin
		// excepcion -- eso no se throttlea, solo el log de abajo.
		if v.Witness != nil {
			if val < v.Witness.Min || val > v.Witness.Max {
				// El log si se throttlea (a 1 poleo/s serian ~86000 lineas
				// por dia por variable): se avisa en la transicion (n==1,
				// para no perderse el momento en que empezo) y despues cada
				// witnessLogEvery ciclos, para que la anomalia siga visible
				// sin ahogar el log. El rechazo de arriba (el continue) no
				// depende de esto.
				p.witnessBad[v.Name]++
				if n := p.witnessBad[v.Name]; n == 1 || n%witnessLogEvery == 0 {
					slog.Error("VARIABLE TESTIGO FUERA DE RANGO: revisar offset_protocolo",
						"equipo", p.dev.Name, "variable", v.Name, "valor", val,
						"esperado", []float64{v.Witness.Min, v.Witness.Max}, "ciclos_consecutivos", n)
				}
				continue // no se publica un valor que sabemos mal
			}
			if p.witnessBad[v.Name] > 0 {
				slog.Info("variable testigo de vuelta en rango", "equipo", p.dev.Name, "variable", v.Name, "valor", val)
				delete(p.witnessBad, v.Name)
			}
			slog.Debug("variable testigo verificada", "equipo", p.dev.Name, "variable", v.Name, "valor", val)
		}
		values[v.Name] = val
		raw[idx/16] |= 1 << (idx % 16)
	}
}

// connect abre la conexion respetando el backoff y el limite de conexiones
// por minuto. Hay equipos que no toleran el churn de conexiones: abrir y
// cerrar sin descanso puede dejarlos rechazando Modbus un buen rato.
//
// Ninguna de las dos protecciones bloquea esta goroutine: cuando el backoff o
// el limite por minuto postergan el intento, connect() vuelve enseguida con
// false, poll() reporta el ciclo como inalcanzable, y el ciclo entero sigue
// su curso normal (se sigue publicando, el ticker de Run no se atrasa). Un
// time.Sleep aca adentro tendria el mismo efecto que el bug original: el
// ciclo dejaria de avanzar mientras "espera".
func (p *Poller) connect() bool {
	now := time.Now()
	if now.Before(p.nextAttempt) {
		return false
	}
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
		} else {
			p.backoff *= 2
		}
		if max := p.dev.Conn.BackoffMax; max > 0 && p.backoff > max {
			p.backoff = max
		}
		if p.backoff > 0 {
			p.nextAttempt = now.Add(p.backoff)
		}
		return false
	}
	p.backoff = 0
	p.nextAttempt = time.Time{}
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
