package history

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/poller"
)

func openTemp(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("no abre: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestHeartbeat(t *testing.T) {
	db := openTemp(t)
	ts := time.Unix(1755000000, 0).UTC()
	if err := db.Heartbeat("AMB", ts, 42); err != nil {
		t.Fatal(err)
	}
	got, ok := db.LastHeartbeat("AMB")
	if !ok || !got.Equal(ts) {
		t.Fatalf("latido incorrecto: %v ok=%v", got, ok)
	}
}

func TestHeartbeatDoesNotGrow(t *testing.T) {
	db := openTemp(t)
	t0 := time.Unix(1755000000, 0).UTC()
	for i := 0; i < 50; i++ {
		db.Heartbeat("AMB", t0.Add(time.Duration(i)*time.Second), uint16(i))
	}
	var n int
	if err := db.sql.QueryRow(`SELECT COUNT(*) FROM estado`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("el latido tiene que ser una sola fila por equipo, hay %d", n)
	}
}

func TestRecordOutage(t *testing.T) {
	db := openTemp(t)
	t0 := time.Unix(1755000000, 0).UTC()
	err := db.RecordEvent("AMB", poller.Event{
		Kind: poller.OutageOpened, Start: t0, Vars: []string{"TempExterior"}, Cycles: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RecordEvent("AMB", poller.Event{Kind: poller.OutageClosed, End: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	outs, err := db.Outages(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(outs) != 1 {
		t.Fatalf("se esperaba 1 corte, hubo %d", len(outs))
	}
	if outs[0].End == "" {
		t.Fatal("el corte tenia que quedar cerrado")
	}
	if outs[0].Device != "AMB" {
		t.Fatalf("equipo incorrecto: %q", outs[0].Device)
	}
}

func TestMicrocutIsRecordedClosed(t *testing.T) {
	db := openTemp(t)
	t0 := time.Unix(1755000000, 0).UTC()
	db.RecordEvent("AMB", poller.Event{
		Kind: poller.Microcut, Start: t0, End: t0.Add(3 * time.Second),
		Vars: []string{"TempExterior"}, Cycles: 3,
	})
	outs, _ := db.Outages(10)
	if len(outs) != 1 || outs[0].Kind != "microcorte" || outs[0].End == "" {
		t.Fatalf("microcorte mal registrado: %+v", outs)
	}
}

func TestDetectGap(t *testing.T) {
	db := openTemp(t)
	t0 := time.Unix(1755000000, 0).UTC()
	db.Heartbeat("AMB", t0, 1)
	// El gateway estuvo caido una hora.
	if err := db.DetectGap("AMB", t0.Add(time.Hour), 15*time.Second); err != nil {
		t.Fatal(err)
	}
	outs, _ := db.Outages(10)
	if len(outs) != 1 || outs[0].Kind != "gateway" {
		t.Fatalf("se esperaba un corte de tipo gateway, hubo %+v", outs)
	}
}

func TestDetectGapDoesNotRecordIfBrief(t *testing.T) {
	db := openTemp(t)
	t0 := time.Unix(1755000000, 0).UTC()
	db.Heartbeat("AMB", t0, 1)
	db.DetectGap("AMB", t0.Add(3*time.Second), 15*time.Second)
	outs, _ := db.Outages(10)
	if len(outs) != 0 {
		t.Fatalf("un reinicio rapido no es corte, hubo %+v", outs)
	}
}

func TestEvidence(t *testing.T) {
	db := openTemp(t)
	t0 := time.Unix(1755000000, 0).UTC()
	err := db.RecordEvidence("AMB", t0, 5, []uint16{0x7FFB}, map[string]float64{"TempExterior": 25.5})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	db.sql.QueryRow(`SELECT COUNT(*) FROM evidencia`).Scan(&n)
	if n != 1 {
		t.Fatalf("se esperaba 1 fila de evidencia, hay %d", n)
	}
}

// TestRecordEventConcurrent reproduce la arquitectura real del gateway: una
// goroutine de poleo por equipo, todas compartiendo la misma *DB. openID es
// un mapa comun a todos los equipos, asi que aunque cada goroutine de este
// test solo toca su propio equipo, las lecturas/escrituras del mapa en si
// se intercalan igual. Sin proteccion, `go test -race` tiene que reportar
// la carrera (y en produccion dispara "concurrent map writes", que aborta
// el proceso entero por un corte en un solo equipo).
func TestRecordEventConcurrent(t *testing.T) {
	db := openTemp(t)
	t0 := time.Unix(1755000000, 0).UTC()
	devices := []string{"AMB", "MED", "INV", "SUB"}

	var wg sync.WaitGroup
	for _, dev := range devices {
		wg.Add(1)
		go func(dev string) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				db.RecordEvent(dev, poller.Event{
					Kind: poller.OutageOpened, Start: t0, Vars: []string{"X"}, Cycles: 1,
				})
				db.RecordEvent(dev, poller.Event{
					Kind: poller.OutageUpdated, Vars: []string{"X"}, Cycles: 2,
				})
				db.RecordEvent(dev, poller.Event{
					Kind: poller.OutageClosed, End: t0.Add(time.Minute),
				})
			}
		}(dev)
	}
	wg.Wait()
}
