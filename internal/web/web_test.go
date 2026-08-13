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

// ambientDevice es el equipo AMB de pruebas: una sola variable, publicacion
// compacta, tal como lo usan todos los tests de este paquete.
func ambientDevice() *device.Device {
	return &device.Device{
		Name:    "AMB",
		Conn:    device.ConnConfig{Host: "h", Port: 502},
		Poll:    device.PollConfig{Interval: time.Second},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Compact, Base: 0, Diag: 10},
		Variables: []device.Variable{
			{Name: "TempExterior", FC: 3, Type: device.Float32, Order: device.ABCD, Scale: 1, Units: "C"},
		},
	}
}

// newStoreAndHandler arma un datastore con el equipo AMB (sin publicar
// ningun ciclo todavia) y el handler HTTP montado sobre el, para que cada
// test decida por si mismo que ciclos (si alguno) publicar antes de pegarle
// al endpoint.
func newStoreAndHandler(t *testing.T) (*store.Store, http.Handler) {
	t.Helper()
	st := store.New([]*device.Device{ambientDevice()})
	db, err := history.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return st, New(st, db, nil).Handler()
}

func buildHandler(t *testing.T) http.Handler {
	t.Helper()
	st, h := newStoreAndHandler(t)
	st.Update("AMB", map[string]float64{"TempExterior": 25.5}, []uint16{1}, 3, time.Now().Unix(), store.StatusOK)
	return h
}

// salud pega a /api/salud y devuelve la fila del equipo AMB (se asume que es
// el unico equipo del datastore de prueba).
func salud(t *testing.T, h http.Handler) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/salud", nil))
	if rec.Code != 200 {
		t.Fatalf("codigo %d", rec.Code)
	}
	var out []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("json invalido: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("se esperaba un equipo, hubo %d", len(out))
	}
	return out[0]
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

// Hallazgo de la re-revision: el arreglo de la edad del dato (Important 4)
// llego a /api/salud pero no a /api/values ni al panel /, que seguian
// calculando (y rotulando) la edad contra el latido. /api/values tiene que
// exponer el epoch de la ultima lectura BUENA por separado del latido, para
// que el panel pueda mostrar las dos cosas rotuladas por lo que son.
func TestAPIValuesExposesBothEpochAndLastGoodEpoch(t *testing.T) {
	st, h := newStoreAndHandler(t)
	staleEpoch := time.Now().Add(-90 * time.Second).Unix()
	st.Update("AMB", map[string]float64{"TempExterior": 25.5}, []uint16{1}, 1, staleEpoch, store.StatusOK)
	// El segundo ciclo no trajo ningun dato bueno: el latido sigue
	// avanzando (el gateway sigue vivo), pero epoch_dato_ok tiene que
	// quedar congelado en el ciclo anterior.
	freshEpoch := time.Now().Unix()
	st.Update("AMB", nil, []uint16{0}, 2, freshEpoch, store.StatusUnreachable)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/values", nil))
	if rec.Code != 200 {
		t.Fatalf("codigo %d", rec.Code)
	}
	var out map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("json invalido: %v", err)
	}
	amb, ok := out["AMB"]
	if !ok {
		t.Fatalf("falta el equipo AMB en la respuesta: %v", out)
	}
	if got := int64(amb["epoch"].(float64)); got != freshEpoch {
		t.Fatalf("epoch (el latido) tiene que ser el del ultimo ciclo (%d), hubo %d", freshEpoch, got)
	}
	if _, ok := amb["epoch_dato_ok"]; !ok {
		t.Fatal("falta epoch_dato_ok en la respuesta: sin esto el panel no puede mostrar la edad real del dato")
	}
	if got := int64(amb["epoch_dato_ok"].(float64)); got != staleEpoch {
		t.Fatalf("epoch_dato_ok tiene que quedar congelado en el ultimo ciclo con dato bueno (%d), hubo %d",
			staleEpoch, got)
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

// TestAPIHealthSinCicloNuncaCompletado cubre el hallazgo del revisor: un
// equipo que nunca termino un ciclo de poleo (mal configurado desde el
// arranque, por ejemplo) tiene status.Status en su cero-valor, que es el
// mismo numero que "todo OK". El endpoint de salud no debe confundir "nunca
// hubo dato" con "esta sano": es el caso mas grave posible para un chequeo
// externo que depende de este endpoint para enterarse de que algo no
// responde.
func TestAPIHealthSinCicloNuncaCompletado(t *testing.T) {
	_, h := newStoreAndHandler(t)
	item := salud(t, h)
	if item["datos_ok"] != false {
		t.Fatalf("datos_ok deberia ser false sin ningun ciclo completado: %v", item)
	}
	if edad, ok := item["edad_dato_s"].(float64); !ok || int64(edad) != -1 {
		t.Fatalf("edad_dato_s deberia ser el centinela -1 sin datos: %v", item)
	}
}

// TestAPIHealthConCicloExitoso confirma que un equipo con un ciclo bueno
// reciente si se reporta sano, para que la correccion del caso anterior no
// termine marcando todo como no-ok.
func TestAPIHealthConCicloExitoso(t *testing.T) {
	st, h := newStoreAndHandler(t)
	st.Update("AMB", map[string]float64{"TempExterior": 25.5}, []uint16{1}, 1, time.Now().Unix(), store.StatusOK)
	item := salud(t, h)
	if item["datos_ok"] != true {
		t.Fatalf("datos_ok deberia ser true con un ciclo OK reciente: %v", item)
	}
}

// TestAPIHealthEquipoQueCaeTrasCiclosPrevios cubre el otro extremo: un
// equipo que si llego a responder pero despues empezo a fallar. Con
// ciclos previos de por medio, epoch > 0 pero el status ya no es OK.
//
// Revisado por el hallazgo Important de la revision (edad del dato): la
// version original de este test pasaba time.Now() como epoch en LOS DOS
// Update (el bueno y el que cae), lo que codificaba sin querer el
// comportamiento roto -- con los dos epochs practicamente iguales, no habia
// forma de que un test viera la diferencia entre "la edad se congela en el
// ultimo dato bueno" (correcto) y "la edad sigue el latido de cada ciclo"
// (el bug: se queda clavada cerca de cero). Con un epoch viejo a proposito
// en el ciclo bueno y "ahora" en el que cae, edad_dato_s tiene que reflejar
// la antiguedad real (~90s), no el instante del ultimo latido.
func TestAPIHealthEquipoQueCaeTrasCiclosPrevios(t *testing.T) {
	st, h := newStoreAndHandler(t)
	staleEpoch := time.Now().Add(-90 * time.Second).Unix()
	st.Update("AMB", map[string]float64{"TempExterior": 25.5}, []uint16{1}, 1, staleEpoch, store.StatusOK)
	// El segundo ciclo no trajo NINGUN dato bueno (values nil): el epoch que
	// se publica es el de ESTE ciclo (el latido, el gateway sigue vivo y
	// poleando), pero no tiene que mover la edad del dato.
	st.Update("AMB", nil, []uint16{0}, 2, time.Now().Unix(), store.StatusUnreachable)
	item := salud(t, h)
	if item["datos_ok"] != false {
		t.Fatalf("datos_ok deberia ser false tras caer, aunque haya habido ciclos previos: %v", item)
	}
	edad, ok := item["edad_dato_s"].(float64)
	if !ok || edad < 80 {
		t.Fatalf("edad_dato_s tenia que reflejar la ultima lectura buena (~90s atras), no el latido "+
			"de este ciclo (que daria ~0): %v", item)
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
