package poller

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
	"github.com/juanandresdavila/modbus-mapper/internal/mbtcp"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
)

// fakeHistory es una implementacion en memoria de la interfaz History, para
// no tocar SQLite ni archivos temporales en estos tests. Ademas es la unica
// forma de testear el ciclo de poleo desde un test "caja blanca" (package
// poller, no poller_test): internal/history importa este paquete (por
// poller.Event), asi que si este archivo importara internal/history para
// usar history.DB se formaria un ciclo de imports en el binario de test,
// aunque el codigo de produccion (poller.go) ya no importe history.
//
// La satisfaccion real de la interfaz por parte de history.DB se verifica
// aparte, con una asercion de compilacion en internal/history.
type fakeHistory struct {
	mu         sync.Mutex
	heartbeats int
	events     []Event
	evidence   int
	gapCalls   int
}

func newFakeHistory() *fakeHistory { return &fakeHistory{} }

func (f *fakeHistory) Heartbeat(dev string, ts time.Time, cycle uint16) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heartbeats++
	return nil
}

func (f *fakeHistory) RecordEvent(dev string, ev Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, ev)
	return nil
}

func (f *fakeHistory) RecordEvidence(dev string, ts time.Time, cycle uint16, mask []uint16, values map[string]float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.evidence++
	return nil
}

func (f *fakeHistory) DetectGap(dev string, now time.Time, threshold time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gapCalls++
	return nil
}

func testDevice(addr string) *device.Device {
	host, port := splitHostPort(addr)
	return &device.Device{
		Name: "FAKE",
		Conn: device.ConnConfig{Host: host, Port: port, Timeout: 200 * time.Millisecond,
			BackoffInitial: 10 * time.Millisecond, BackoffMax: 50 * time.Millisecond},
		Poll:    device.PollConfig{Interval: 50 * time.Millisecond, Grace: 0, Watchdog: time.Second},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Compact, Base: 0, Diag: 10},
		Variables: []device.Variable{
			{Name: "v1", Unit: 1, FC: 3, Addr: 0, Type: device.Float32, Order: device.ABCD, Scale: 1},
			{Name: "v2", Unit: 1, FC: 3, Addr: 2, Type: device.Float32, Order: device.ABCD, Scale: 1},
		},
	}
}

// bigTestDevice arma un equipo de n variables Float32, separadas lo bastante
// (mas que el hueco maximo que tolera GroupBlocks) para que cada una quede en
// su propio bloque: asi el handler puede fallar una variable puntual con una
// excepcion Modbus real, sin depender de trucos de tamaño de respuesta.
func bigTestDevice(addr string, n int) *device.Device {
	host, port := splitHostPort(addr)
	vars := make([]device.Variable, n)
	for i := 0; i < n; i++ {
		vars[i] = device.Variable{
			Name: fmt.Sprintf("v%d", i), Unit: 1, FC: 3,
			Addr: uint16(i * 20), Type: device.Float32, Order: device.ABCD, Scale: 1,
		}
	}
	return &device.Device{
		Name: "BIG",
		Conn: device.ConnConfig{Host: host, Port: port, Timeout: 200 * time.Millisecond,
			BackoffInitial: 10 * time.Millisecond, BackoffMax: 50 * time.Millisecond},
		Poll:      device.PollConfig{Interval: 50 * time.Millisecond, Grace: 0, Watchdog: time.Second},
		Publish:   device.PublishConfig{Unit: 1, Mode: device.Compact, Base: 0, Diag: 500},
		Variables: vars,
	}
}

func startPoller(t *testing.T, d *device.Device) (*Poller, *store.Store, context.CancelFunc) {
	t.Helper()
	st := store.New([]*device.Device{d})
	p := New(d, st, newFakeHistory())
	ctx, cancel := context.WithCancel(context.Background())
	go p.Run(ctx)
	t.Cleanup(cancel)
	return p, st, cancel
}

func waitFor(t *testing.T, cond func() bool, timeout time.Duration, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout esperando: %s", msg)
}

func TestPollsAndPublishes(t *testing.T) {
	srv := mbtcp.NewTestServer(t, fixedFloat(50.0))
	defer srv.Close()
	p, st, _ := startPoller(t, testDevice(srv.Addr()))

	waitFor(t, func() bool { return p.Stats().Cycles > 2 }, 2*time.Second, "que avance el ciclo")
	snap := st.Snapshot("FAKE")
	if snap.Values["v1"] != 50.0 {
		t.Fatalf("valor publicado incorrecto: %v", snap.Values["v1"])
	}
	if snap.Status != store.StatusOK {
		t.Fatalf("estado incorrecto: %v", snap.Status)
	}
}

// El enlace se cae y tiene que recuperarse solo, rapido: es la razon de ser
// de la reconexion automatica.
func TestReconnectsOnItsOwn(t *testing.T) {
	srv := mbtcp.NewTestServer(t, fixedFloat(50.0))
	defer srv.Close()
	p, st, _ := startPoller(t, testDevice(srv.Addr()))

	waitFor(t, func() bool { return p.Stats().Cycles > 2 }, 2*time.Second, "arranque")
	srv.Drop()

	waitFor(t, func() bool { return p.Stats().Reconnects > 0 }, 2*time.Second, "que detecte la caida")
	waitFor(t, func() bool {
		return st.Snapshot("FAKE").Status == store.StatusOK
	}, 3*time.Second, "que se recupere solo")
}

// Lo que fallaba antes: el ciclo dejaba de avanzar y la mascara quedaba
// congelada publicando "todo OK" sobre un socket muerto.
func TestCycleKeepsAdvancingWhileDeviceIsDown(t *testing.T) {
	srv := mbtcp.NewTestServer(t, fixedFloat(1))
	p, st, _ := startPoller(t, testDevice(srv.Addr()))
	waitFor(t, func() bool { return p.Stats().Cycles > 2 }, 2*time.Second, "arranque")

	srv.Close() // el equipo desaparece del todo
	before := p.Stats().Cycles
	time.Sleep(400 * time.Millisecond)

	if p.Stats().Cycles <= before {
		t.Fatal("el ciclo tiene que seguir avanzando con el equipo caido")
	}
	if snap := st.Snapshot("FAKE"); snap.Status == store.StatusOK {
		t.Fatal("con el equipo caido el estado NO puede seguir siendo OK")
	}
}

func TestVariableExceptionDoesNotAbortCycle(t *testing.T) {
	// v1 responde, v2 da excepcion: el ciclo sigue y la mascara marca solo v2.
	srv := mbtcp.NewTestServer(t, func(fc, unit byte, addr, count uint16) ([]byte, *mbtcp.SlaveError) {
		if addr >= 2 {
			return nil, &mbtcp.SlaveError{Function: fc, Code: 2}
		}
		return []byte{0x42, 0x48, 0x00, 0x00}, nil // 50.0
	})
	defer srv.Close()

	d := testDevice(srv.Addr())
	p, st, _ := startPoller(t, d)
	waitFor(t, func() bool { return p.Stats().Cycles > 3 }, 2*time.Second, "arranque")

	snap := st.Snapshot("FAKE")
	if snap.Status != store.StatusPartial {
		t.Fatalf("se esperaba estado parcial, hubo %v", snap.Status)
	}
	if snap.Values["v1"] != 50.0 {
		t.Fatalf("v1 tenia que leerse igual: %v", snap.Values["v1"])
	}
}

// Aviso de revisiones anteriores: un equipo real puede tener mas de 16
// variables, que es cuando la mascara de validez necesita mas de una
// palabra de 16 bits y aparece una clase entera de errores de indexado
// (bit i/16 en la palabra equivocada, palabras que faltan, etc). Este test
// no esta en el brief; lo agrega esta tarea a proposito.
func TestMaskCorrectForDeviceWithMoreThan16Variables(t *testing.T) {
	const n = 20
	const failIdx = 17 // en la segunda palabra de la mascara (17/16 == 1)
	failAddr := uint16(failIdx * 20)

	srv := mbtcp.NewTestServer(t, func(fc, unit byte, addr, count uint16) ([]byte, *mbtcp.SlaveError) {
		if addr == failAddr {
			return nil, &mbtcp.SlaveError{Function: fc, Code: 2}
		}
		b := device.EncodeFloat32(50.0)
		return []byte{byte(b[0] >> 8), byte(b[0]), byte(b[1] >> 8), byte(b[1])}, nil
	})
	defer srv.Close()

	d := bigTestDevice(srv.Addr(), n)
	p, st, _ := startPoller(t, d)
	waitFor(t, func() bool { return p.Stats().Cycles > 2 }, 2*time.Second, "arranque")

	snap := st.Snapshot("BIG")
	wantWords := (n + 15) / 16
	if len(snap.Mask) != wantWords {
		t.Fatalf("la mascara tenia que tener %d palabras para %d variables, tiene %d",
			wantWords, n, len(snap.Mask))
	}
	for i := 0; i < n; i++ {
		bit := snap.Mask[i/16]&(1<<(i%16)) != 0
		want := i != failIdx
		if bit != want {
			t.Fatalf("variable v%d (bit %d de la palabra %d): mascara=%v, se esperaba %v",
				i, i%16, i/16, bit, want)
		}
	}
	if snap.Status != store.StatusPartial {
		t.Fatalf("se esperaba estado parcial, hubo %v", snap.Status)
	}
	if snap.Failed != 1 {
		t.Fatalf("se esperaba 1 variable fallada, hubo %d", snap.Failed)
	}
	for i := 0; i < n; i++ {
		if i == failIdx {
			continue
		}
		name := fmt.Sprintf("v%d", i)
		if snap.Values[name] != 50.0 {
			t.Fatalf("%s tenia que leerse igual: %v", name, snap.Values[name])
		}
	}
}

// witnessTestDevice arma un equipo con las variables (y sus testigos, si
// declaran uno) que reciba. Dos variables separadas 100 registros entre si
// caen en bloques Modbus distintos (maxGap de GroupBlocks es 8), asi el
// handler puede fallar/pasar la testigo de una sin afectar a la otra.
func witnessTestDevice(addr string, vars ...device.Variable) *device.Device {
	host, port := splitHostPort(addr)
	return &device.Device{
		Name: "WIT",
		Conn: device.ConnConfig{Host: host, Port: port, Timeout: 200 * time.Millisecond,
			BackoffInitial: 10 * time.Millisecond, BackoffMax: 50 * time.Millisecond},
		Poll:      device.PollConfig{Interval: 50 * time.Millisecond, Grace: 0, Watchdog: time.Second},
		Publish:   device.PublishConfig{Unit: 1, Mode: device.Compact, Base: 0, Diag: 300},
		Variables: vars,
	}
}

// addrValueHandler responde un Float32 fijo segun la direccion pedida (la
// del bloque, no la de una variable individual). Una direccion sin entrada
// en el mapa contesta excepcion, para notar de inmediato un test mal armado.
func addrValueHandler(values map[uint16]float64) mbtcp.Handler {
	return func(fc, unit byte, addr, count uint16) ([]byte, *mbtcp.SlaveError) {
		v, ok := values[addr]
		if !ok {
			return nil, &mbtcp.SlaveError{Function: fc, Code: 2}
		}
		b := device.EncodeFloat32(v)
		return []byte{byte(b[0] >> 8), byte(b[0]), byte(b[1] >> 8), byte(b[1])}, nil
	}
}

// Critical de la revision: p.witnessDone (el flag original del brief) se
// ponia en true al terminar CUALQUIER bloque, no al terminar el ciclo ni al
// evaluar una testigo puntual. Con la testigo en el segundo bloque (lo
// habitual: GroupBlocks corta bloques distintos todo el tiempo), el flag ya
// estaba en true cuando le tocaba el turno y el chequeo nunca corria: un
// offset de protocolo mal configurado podia publicar un valor absurdo sin
// ningun aviso. Repro exacto del hallazgo: v1 sin testigo en el primer
// bloque, v2 con testigo [0,10] en el segundo, valor real 999.0.
func TestWitnessCheckedEvenWhenNotInFirstBlock(t *testing.T) {
	srv := mbtcp.NewTestServer(t, addrValueHandler(map[uint16]float64{
		0:   5.0,   // v1, sin testigo
		100: 999.0, // v2, testigo [0,10], fuera de rango
	}))
	defer srv.Close()

	d := witnessTestDevice(srv.Addr(),
		device.Variable{Name: "v1", Unit: 1, FC: 3, Addr: 0, Type: device.Float32, Order: device.ABCD, Scale: 1},
		device.Variable{Name: "v2", Unit: 1, FC: 3, Addr: 100, Type: device.Float32, Order: device.ABCD, Scale: 1,
			Witness: &device.Range{Min: 0, Max: 10}},
	)
	p, st, _ := startPoller(t, d)
	waitFor(t, func() bool { return p.Stats().Cycles > 2 }, 2*time.Second, "arranque")

	snap := st.Snapshot("WIT")
	if _, ok := snap.Values["v2"]; ok {
		t.Fatalf("v2 (testigo fuera de rango, en el segundo bloque) no tenia que publicarse, se publico %v",
			snap.Values["v2"])
	}
	if snap.Values["v1"] != 5.0 {
		t.Fatalf("v1 tenia que publicarse igual: %v", snap.Values["v1"])
	}
	if snap.Status == store.StatusOK {
		t.Fatal("con la testigo fuera de rango el estado no puede quedar OK")
	}
}

func TestWitnessInRangePublishesNormally(t *testing.T) {
	srv := mbtcp.NewTestServer(t, addrValueHandler(map[uint16]float64{
		0:   5.0,
		100: 7.0, // dentro de [0,10]
	}))
	defer srv.Close()

	d := witnessTestDevice(srv.Addr(),
		device.Variable{Name: "v1", Unit: 1, FC: 3, Addr: 0, Type: device.Float32, Order: device.ABCD, Scale: 1},
		device.Variable{Name: "v2", Unit: 1, FC: 3, Addr: 100, Type: device.Float32, Order: device.ABCD, Scale: 1,
			Witness: &device.Range{Min: 0, Max: 10}},
	)
	p, st, _ := startPoller(t, d)
	waitFor(t, func() bool { return p.Stats().Cycles > 2 }, 2*time.Second, "arranque")

	snap := st.Snapshot("WIT")
	if snap.Values["v2"] != 7.0 {
		t.Fatalf("v2 (testigo dentro de rango) tenia que publicarse: %v", snap.Values["v2"])
	}
	if snap.Status != store.StatusOK {
		t.Fatalf("estado esperado OK, hubo %v", snap.Status)
	}
}

// Un equipo puede declarar mas de una variable testigo, en bloques
// distintos: las dos se tienen que evaluar de forma independiente en el
// mismo ciclo (una en rango no "gasta" la proteccion de la otra).
func TestBothWitnessesEvaluatedIndependently(t *testing.T) {
	srv := mbtcp.NewTestServer(t, addrValueHandler(map[uint16]float64{
		0:   5.0,   // v1, testigo [0,10], dentro de rango
		100: 999.0, // v2, testigo [0,10], fuera de rango
	}))
	defer srv.Close()

	d := witnessTestDevice(srv.Addr(),
		device.Variable{Name: "v1", Unit: 1, FC: 3, Addr: 0, Type: device.Float32, Order: device.ABCD, Scale: 1,
			Witness: &device.Range{Min: 0, Max: 10}},
		device.Variable{Name: "v2", Unit: 1, FC: 3, Addr: 100, Type: device.Float32, Order: device.ABCD, Scale: 1,
			Witness: &device.Range{Min: 0, Max: 10}},
	)
	p, st, _ := startPoller(t, d)
	waitFor(t, func() bool { return p.Stats().Cycles > 2 }, 2*time.Second, "arranque")

	snap := st.Snapshot("WIT")
	if snap.Values["v1"] != 5.0 {
		t.Fatalf("v1 (testigo en rango) tenia que publicarse: %v", snap.Values["v1"])
	}
	if _, ok := snap.Values["v2"]; ok {
		t.Fatalf("v2 (testigo fuera de rango) no tenia que publicarse, se publico %v", snap.Values["v2"])
	}
}

// Cada variable resuelve su propio offset de protocolo segun su espacio de
// direcciones (ver device.Device.OffsetFor). decodeBlock es el punto del
// poller que hace esa cuenta para traducir la direccion del bloque (ya con
// el offset aplicado) a un indice dentro de los bytes crudos que llegaron
// por la red; un equipo con offsets de bits y de registros distintos tiene
// que decodificar las dos sin mezclar uno con el otro.
func TestDecodeBlockResolvesOffsetPerVariableSpace(t *testing.T) {
	bits := -1
	regs := -40000
	d := &device.Device{
		Name:            "PROT",
		BitsOffset:      &bits,
		RegistersOffset: &regs,
		Variables: []device.Variable{
			{Name: "coil", FC: 1, Addr: 10, Type: device.Bool, Order: device.ABCD, Scale: 1},      // proto 9
			{Name: "reg", FC: 3, Addr: 40048, Type: device.Float32, Order: device.ABCD, Scale: 1}, // proto 48
		},
	}
	p := &Poller{dev: d}
	values := map[string]float64{}
	raw := make([]uint16, 1)

	// Bloque de coils: direccion de protocolo 8, 8 bits en 1 byte. El coil
	// (proto 9, offset de bits -1) cae en el bit 1 del byte.
	coilBlock := device.Block{FC: 1, Addr: 8, Count: 8, Vars: []int{0}}
	p.decodeBlock(coilBlock, []byte{0b00000010}, values, raw)
	if values["coil"] != 1 {
		t.Fatalf("el coil (offset de bits -1) se decodifico mal: %v", values)
	}

	// Bloque de holding: direccion de protocolo 48 (offset de registros
	// -40000), un Float32 de 42.5.
	regBlock := device.Block{FC: 3, Addr: 48, Count: 2, Vars: []int{1}}
	regsData := device.EncodeFloat32(42.5)
	data := []byte{byte(regsData[0] >> 8), byte(regsData[0]), byte(regsData[1] >> 8), byte(regsData[1])}
	p.decodeBlock(regBlock, data, values, raw)
	if values["reg"] != 42.5 {
		t.Fatalf("el holding register (offset de registros -40000) se decodifico mal: %v", values)
	}
}

// Important de la revision: si oneCycle entra en panico antes de llegar a
// store.Update, el store queda con el estado del ultimo ciclo bueno --que
// puede ser OK-- publicado para siempre si el panico es deterministico. Se
// corrompe a mano un indice de variable invalido en el primer bloque (mismo
// mecanismo con el que un bug de codigo futuro podria disparar un panico
// real: un indice fuera de rango en device.Block.Vars) para forzar un
// panico repetible sin depender de que exista hoy un camino alcanzable para
// provocarlo desde afuera.
func TestPanicInCycleMarksDeviceUnreliableAndKeepsPolling(t *testing.T) {
	srv := mbtcp.NewTestServer(t, fixedFloat(50.0))
	defer srv.Close()

	d := testDevice(srv.Addr())
	st := store.New([]*device.Device{d})
	p := New(d, st, newFakeHistory())
	p.blocks[0].Vars = []int{99} // indice invalido: dev.Variables tiene 2

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go p.Run(ctx)

	waitFor(t, func() bool { return p.Stats().Cycles > 3 }, 2*time.Second,
		"que el poleo siga vivo pese al panico")

	if snap := st.Snapshot("FAKE"); snap.Status == store.StatusOK {
		t.Fatal("tras un panico recuperado el equipo NO puede seguir publicado como OK")
	}
}

// unreachableDevice apunta a un puerto donde nada escucha, para forzar
// fallos de conexion deterministicos y repetidos sin depender de un
// TestServer que haya que abrir y cerrar.
func unreachableDevice(name string, backoffInitial, backoffMax, interval time.Duration) *device.Device {
	return &device.Device{
		Name: name,
		Conn: device.ConnConfig{Host: "127.0.0.1", Port: 1, Timeout: 50 * time.Millisecond,
			BackoffInitial: backoffInitial, BackoffMax: backoffMax},
		Poll:    device.PollConfig{Interval: interval, Grace: 0, Watchdog: time.Hour},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Compact, Base: 0, Diag: 10},
		Variables: []device.Variable{
			{Name: "v1", Unit: 1, FC: 3, Addr: 0, Type: device.Float32, Order: device.ABCD, Scale: 1},
		},
	}
}

// Important de la revision: p.backoff se calculaba y se duplicaba pero
// nada lo usaba para frenar el proximo intento -- el unico freno real era
// el limite de conexiones por minuto, que por default esta en cero (osea
// deshabilitado). TestBackoffGrowsAndCapsAtMax prueba la aritmetica del
// backoff en si (inicial, duplicado, tope) de forma determinista, llamando
// a connect() directo en vez de esperar relojes reales.
func TestBackoffGrowsAndCapsAtMax(t *testing.T) {
	d := unreachableDevice("GROW", 10*time.Millisecond, 35*time.Millisecond, time.Second)
	st := store.New([]*device.Device{d})
	p := New(d, st, newFakeHistory())

	want := []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 35 * time.Millisecond, 35 * time.Millisecond}
	for i, w := range want {
		p.nextAttempt = time.Time{} // fuerza el intento sin esperar el reloj real
		if p.connect() {
			t.Fatalf("intento %d: se esperaba que fallara (nada escucha en el puerto 1)", i)
		}
		if p.backoff != w {
			t.Fatalf("intento %d: backoff = %v, se esperaba %v", i, p.backoff, w)
		}
	}
}

// El backoff tiene que postergar el proximo intento SIN bloquear la
// goroutine (nada de time.Sleep: eso repetiria el bug original, donde el
// ciclo dejaba de avanzar). connect() tiene que volver de inmediato cuando
// todavia esta en backoff, y ese intento postergado no cuenta como un nuevo
// fallo de Dial.
func TestBackoffPostponesNextAttemptWithoutBlocking(t *testing.T) {
	d := unreachableDevice("POSTPONE", 30*time.Millisecond, 100*time.Millisecond, time.Second)
	st := store.New([]*device.Device{d})
	p := New(d, st, newFakeHistory())

	if p.connect() {
		t.Fatal("se esperaba que fallara (nada escucha en el puerto 1)")
	}
	before := p.Stats().ConnectFails
	if !p.nextAttempt.After(time.Now()) {
		t.Fatal("se esperaba que el proximo intento quedara postergado")
	}

	start := time.Now()
	ok := p.connect()
	elapsed := time.Since(start)
	if ok {
		t.Fatal("todavia en backoff, no tenia que conectar")
	}
	if elapsed > 10*time.Millisecond {
		t.Fatalf("connect() bloqueo en vez de volver de inmediato: %v", elapsed)
	}
	if got := p.Stats().ConnectFails; got != before {
		t.Fatalf("un intento postergado por backoff no tiene que sumar otro fallo de Dial: antes=%d ahora=%d",
			before, got)
	}
}

// Una conexion exitosa tiene que resetear el backoff: si no, un equipo que
// tuvo problemas transitorios de red quedaria esperando cada vez mas entre
// intentos aunque ya este respondiendo bien de nuevo.
func TestBackoffResetsAfterSuccessfulConnection(t *testing.T) {
	d := unreachableDevice("RESET", 10*time.Millisecond, 40*time.Millisecond, time.Second)
	st := store.New([]*device.Device{d})
	p := New(d, st, newFakeHistory())

	if p.connect() {
		t.Fatal("se esperaba que fallara (nada escucha en el puerto 1)")
	}
	if p.backoff != d.Conn.BackoffInitial {
		t.Fatalf("backoff inicial incorrecto: %v", p.backoff)
	}

	// Se agota el backoff a mano y se apunta al equipo real: el proximo
	// intento tiene que conectar y resetear tanto el backoff como
	// nextAttempt.
	p.nextAttempt = time.Time{}
	srv := mbtcp.NewTestServer(t, fixedFloat(1))
	defer srv.Close()
	host, port := splitHostPort(srv.Addr())
	d.Conn.Host, d.Conn.Port = host, port

	if !p.connect() {
		t.Fatal("se esperaba que conectara contra el equipo real")
	}
	if p.backoff != 0 {
		t.Fatalf("el backoff tenia que resetearse tras una conexion exitosa: %v", p.backoff)
	}
	if !p.nextAttempt.IsZero() {
		t.Fatalf("nextAttempt tenia que resetearse tras una conexion exitosa: %v", p.nextAttempt)
	}
	p.closeConn()
}

// Integracion de punta a punta: con el equipo caido y el backoff activo,
// el ciclo tiene que seguir avanzando a paso del intervalo de poleo (rapido)
// mientras los intentos de conexion se espacian mucho mas lento (backoff),
// y el equipo tiene que quedar publicado como no confiable, nunca OK.
func TestCycleAdvancesWhileBackoffGatesReconnection(t *testing.T) {
	d := unreachableDevice("BACKOFF_LIVE", 40*time.Millisecond, 160*time.Millisecond, 5*time.Millisecond)
	st := store.New([]*device.Device{d})
	p := New(d, st, newFakeHistory())
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go p.Run(ctx)

	waitFor(t, func() bool { return p.Stats().Cycles > 20 }, 2*time.Second, "que el ciclo avance")

	// Sin backoff, a 5ms de intervalo habria un intento de Dial por tick:
	// ~40+ en lo que tardo en llegar a 20 ciclos. Con el backoff activo
	// (40-160ms) tiene que haber bastante menos.
	if fails := p.Stats().ConnectFails; fails > 10 {
		t.Fatalf("el backoff no esta espaciando los intentos de conexion: %d fallos", fails)
	}
	if snap := st.Snapshot("BACKOFF_LIVE"); snap.Status == store.StatusOK {
		t.Fatal("un equipo inalcanzable no puede publicarse como OK")
	}
}

// --- Hallazgo Important de la revision: la gracia no puede enmascarar la
// caida del enlace entero. Los dos tests de mas abajo son la version de
// integracion (poller + store reales) de los tests unitarios de Machine en
// state_test.go: verifican que el efecto llega hasta lo que el store
// publica, no solo lo que Machine.Step devuelve en aislamiento. ---

func allMaskZero(mask []uint16) bool {
	for _, w := range mask {
		if w != 0 {
			return false
		}
	}
	return true
}

// Subcaso (a): equipo inalcanzable desde el arranque, con gracia
// configurada. Sin el fix, el primer ciclo (mascara cruda en cero) entra en
// la gracia por variable y publica "todo OK" con los registros en su
// cero-valor inicial -- 0.0 marcado como dato valido, la violacion de
// dominio mas grave posible (ver CLAUDE.md, Reglas de dominio).
func TestUnreachableFromStartIgnoresGrace(t *testing.T) {
	d := unreachableDevice("NEVERUP", 10*time.Millisecond, 20*time.Millisecond, 20*time.Millisecond)
	d.Poll.Grace = 5 * time.Second // gracia generosa: no tiene que aplicar igual
	st := store.New([]*device.Device{d})
	p := New(d, st, newFakeHistory())
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go p.Run(ctx)

	waitFor(t, func() bool { return p.Stats().Cycles > 3 }, 2*time.Second, "que el ciclo avance")

	snap := st.Snapshot("NEVERUP")
	if snap.Status != store.StatusUnreachable {
		t.Fatalf("un equipo que nunca conecto tiene que quedar Unreachable, hubo %v", snap.Status)
	}
	if snap.Failed != len(d.Variables) {
		t.Fatalf("con el equipo inalcanzable desde el arranque TODAS las variables tienen que "+
			"contar como falladas (la gracia no puede aplicar sin ningun valor bueno retenido): "+
			"hubo %d de %d", snap.Failed, len(d.Variables))
	}
	if !allMaskZero(snap.Mask) {
		t.Fatalf("la mascara tiene que quedar en cero pese a la gracia configurada, hubo %v", snap.Mask)
	}
}

// Subcaso (b): el equipo funciono normal y despues se cae el enlace entero
// (no una variable puntual). Con gracia configurada, sin el fix esto seguiria
// publicando la mascara vieja (todo OK, con los ultimos valores buenos) hasta
// agotar los `grace` segundos -- la gracia esta pensada para microcortes por
// variable, no para tapar la caida del enlace completo. El timeout corto de
// waitFor (bien por debajo de los 5s de gracia) es lo que hace fallar el test
// sin el fix: si la mascara tarda en caer, se agota esperando.
func TestLinkLostAfterWorkingIgnoresGrace(t *testing.T) {
	srv := mbtcp.NewTestServer(t, fixedFloat(50.0))
	defer srv.Close()
	d := testDevice(srv.Addr())
	d.Poll.Grace = 5 * time.Second // gracia >> intervalo de poleo (50ms)
	st := store.New([]*device.Device{d})
	p := New(d, st, newFakeHistory())
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go p.Run(ctx)

	waitFor(t, func() bool { return p.Stats().Cycles > 2 }, 2*time.Second, "arranque")
	if snap := st.Snapshot("FAKE"); snap.Status != store.StatusOK {
		t.Fatalf("antes de la caida el equipo tiene que estar OK: %v", snap.Status)
	}

	srv.Close() // el equipo entero desaparece: enlace caido, no una variable puntual

	waitFor(t, func() bool {
		return allMaskZero(st.Snapshot("FAKE").Mask)
	}, time.Second, "que la mascara caiga sin esperar la gracia (la caida es del equipo entero)")
}

// El limite de conexiones por minuto (conexiones_por_minuto_max en el YAML)
// es la unica proteccion de campo contra el churn de conexiones que no tenia
// ningun test dedicado -- ver CLAUDE.md, Gotchas de campo: hay equipos que
// rechazan Modbus un buen rato si se los golpea con reconexiones seguidas.
// bypassea el backoff (reseteando nextAttempt en cada intento) para aislar
// especificamente el mecanismo del limite por minuto, no el del backoff
// (que ya tiene su propia cobertura en TestBackoff*).
func TestMaxConnsPerMinuteLimitsAttempts(t *testing.T) {
	d := unreachableDevice("CHURN", 0, 0, time.Second)
	d.Conn.MaxConnsPerMinute = 3
	st := store.New([]*device.Device{d})
	p := New(d, st, newFakeHistory())

	for i := 0; i < 3; i++ {
		p.nextAttempt = time.Time{} // sin backoff (BackoffInitial=0): aislar el limite por minuto
		if p.connect() {
			t.Fatalf("intento %d: se esperaba que fallara (nada escucha en el puerto 1)", i)
		}
	}
	before := p.Stats().ConnectFails
	p.nextAttempt = time.Time{}
	if p.connect() {
		t.Fatal("el cuarto intento tenia que quedar bloqueado por el limite de 3 conexiones por minuto")
	}
	if got := p.Stats().ConnectFails; got != before {
		t.Fatalf("un intento bloqueado por el limite por minuto no tiene que sumar otro fallo de Dial: "+
			"antes=%d ahora=%d", before, got)
	}
}

// countingLogHandler cuenta cuantos records de slog contienen match en su
// mensaje, para verificar que el log de la testigo fuera de rango esta
// throttleado sin depender de parsear texto de stdout/stderr.
type countingLogHandler struct {
	mu    sync.Mutex
	match string
	count int
}

func (h *countingLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *countingLogHandler) Handle(_ context.Context, r slog.Record) error {
	if strings.Contains(r.Message, h.match) {
		h.mu.Lock()
		h.count++
		h.mu.Unlock()
	}
	return nil
}
func (h *countingLogHandler) WithAttrs(_ []slog.Attr) slog.Handler { return h }
func (h *countingLogHandler) WithGroup(_ string) slog.Handler      { return h }
func (h *countingLogHandler) Count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.count
}

// witnessOutOfRangeBlock arma el bloque y los bytes crudos (Float32, ABCD)
// de un unico valor fuera del rango [0,10] declarado como testigo.
func witnessOutOfRangeDevice() (*device.Device, device.Block, []byte) {
	d := &device.Device{
		Name: "WITLOG",
		Variables: []device.Variable{
			{Name: "v", FC: 3, Addr: 0, Type: device.Float32, Order: device.ABCD, Scale: 1,
				Witness: &device.Range{Min: 0, Max: 10}},
		},
	}
	b := device.Block{FC: 3, Addr: 0, Count: 2, Vars: []int{0}}
	regs := device.EncodeFloat32(999.0) // fuera de [0,10]
	data := []byte{byte(regs[0] >> 8), byte(regs[0]), byte(regs[1] >> 8), byte(regs[1])}
	return d, b, data
}

// Grupo B, minor de la revision: el log de la testigo fuera de rango se
// emitia en TODOS los ciclos -- a 1 poleo/s, unas 86000 lineas por dia por
// variable. Throttleado: se avisa en la transicion y despues cada
// witnessLogEvery ciclos, nunca todos.
func TestWitnessLogThrottled(t *testing.T) {
	prevLevel := slog.Default()
	h := &countingLogHandler{match: "TESTIGO FUERA DE RANGO"}
	slog.SetDefault(slog.New(h))
	defer slog.SetDefault(prevLevel)

	d, block, data := witnessOutOfRangeDevice()
	p := &Poller{dev: d}

	const cycles = 130
	for i := 0; i < cycles; i++ {
		values := map[string]float64{}
		raw := make([]uint16, 1)
		p.decodeBlock(block, data, values, raw)
	}
	if got := h.Count(); got >= cycles {
		t.Fatalf("el log de la testigo tiene que estar throttleado, se emitieron %d lineas en %d ciclos", got, cycles)
	}
	if got := h.Count(); got < 2 {
		t.Fatalf("se esperaba al menos la transicion y una repeticion throttleada, hubo %d", got)
	}
}

// Lo unico que se throttlea es el LOG: el rechazo del valor (no publicarlo)
// es incondicional, todos los ciclos, y eso no se toca -- es la salvaguarda
// real contra un offset_protocolo mal configurado.
func TestWitnessRejectsValueEveryCycleRegardlessOfLogThrottle(t *testing.T) {
	d, block, data := witnessOutOfRangeDevice()
	p := &Poller{dev: d}

	const cycles = 130
	for i := 0; i < cycles; i++ {
		values := map[string]float64{}
		raw := make([]uint16, 1)
		p.decodeBlock(block, data, values, raw)
		if _, ok := values["v"]; ok {
			t.Fatalf("ciclo %d: la testigo fuera de rango no tiene que publicarse nunca, throttle o no", i)
		}
	}
	if p.witnessBad["v"] != cycles {
		t.Fatalf("el contador interno tiene que reflejar TODOS los ciclos fallados: %d de %d",
			p.witnessBad["v"], cycles)
	}
}

func fixedFloat(v float32) mbtcp.Handler {
	return func(fc, unit byte, addr, count uint16) ([]byte, *mbtcp.SlaveError) {
		out := make([]byte, 0, count*2)
		for i := uint16(0); i < count; i += 2 {
			b := device.EncodeFloat32(float64(v))
			out = append(out, byte(b[0]>>8), byte(b[0]), byte(b[1]>>8), byte(b[1]))
		}
		return out[:count*2], nil
	}
}

func splitHostPort(addr string) (string, int) {
	h, p, _ := net.SplitHostPort(addr)
	n, _ := strconv.Atoi(p)
	return h, n
}
