package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
	"github.com/juanandresdavila/modbus-mapper/internal/history"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
)

func buildHandler(t *testing.T) http.Handler {
	t.Helper()
	d := &device.Device{
		Name:    "AMB",
		Conn:    device.ConnConfig{Host: "h", Port: 502},
		Poll:    device.PollConfig{Interval: time.Second},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Compact, Base: 0, Diag: 10},
		Variables: []device.Variable{
			{Name: "TempExterior", FC: 3, Type: device.Float32, Order: device.ABCD, Scale: 1, Units: "C"},
		},
	}
	st := store.New([]*device.Device{d})
	st.Update("AMB", map[string]float64{"TempExterior": 25.5}, []uint16{1}, 3, time.Now().Unix(), store.StatusOK)
	db, err := history.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(st, db, nil).Handler()
}

func TestAPIValues(t *testing.T) {
	rec := httptest.NewRecorder()
	buildHandler(t).ServeHTTP(rec, httptest.NewRequest("GET", "/api/values", nil))
	if rec.Code != 200 {
		t.Fatalf("codigo %d", rec.Code)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("json invalido: %v", err)
	}
	if _, ok := out["AMB"]; !ok {
		t.Fatalf("falta el equipo AMB en la respuesta: %v", out)
	}
}

func TestAPIHealth(t *testing.T) {
	rec := httptest.NewRecorder()
	buildHandler(t).ServeHTTP(rec, httptest.NewRequest("GET", "/api/salud", nil))
	if rec.Code != 200 {
		t.Fatalf("codigo %d", rec.Code)
	}
	var out []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("json invalido: %v", err)
	}
	if len(out) != 1 || out[0]["equipo"] != "AMB" {
		t.Fatalf("salud incorrecta: %v", out)
	}
	if _, ok := out[0]["edad_dato_s"]; !ok {
		t.Fatal("falta la edad del dato, que es la mitad de cualquier alarma externa sobre este endpoint")
	}
}

func TestAPIOutages(t *testing.T) {
	rec := httptest.NewRecorder()
	buildHandler(t).ServeHTTP(rec, httptest.NewRequest("GET", "/api/cortes", nil))
	if rec.Code != 200 {
		t.Fatalf("codigo %d", rec.Code)
	}
}

func TestPanelResponds(t *testing.T) {
	for _, route := range []string{"/", "/cortes"} {
		rec := httptest.NewRecorder()
		buildHandler(t).ServeHTTP(rec, httptest.NewRequest("GET", route, nil))
		if rec.Code != 200 {
			t.Fatalf("%s dio codigo %d", route, rec.Code)
		}
	}
}

func TestUnknownRoute(t *testing.T) {
	rec := httptest.NewRecorder()
	buildHandler(t).ServeHTTP(rec, httptest.NewRequest("GET", "/nada", nil))
	if rec.Code != 404 {
		t.Fatalf("se esperaba 404, hubo %d", rec.Code)
	}
}
