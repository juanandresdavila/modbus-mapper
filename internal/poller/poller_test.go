package poller

import (
	"context"
	"fmt"
	"net"
	"strconv"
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
