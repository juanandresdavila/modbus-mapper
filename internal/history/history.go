// Package history persiste cortes y evidencia de fallas en SQLite.
//
// Se historizan SOLO los ciclos con falla: a 1 poleo/s, guardar todo da
// decenas de millones de filas al año. Los valores en regimen normal los
// historiza el SCADA, que para eso esta.
package history

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/juanandresdavila/modbus-mapper/internal/poller"
)

// Outage es un corte o microcorte registrado. Los campos Go van en ingles;
// las etiquetas json (y las columnas de la base) quedan en castellano, que es
// el idioma del resto de la salida de este programa.
type Outage struct {
	ID        int64  `json:"id"`
	Device    string `json:"equipo"`
	Start     string `json:"inicio"`
	End       string `json:"fin"`
	Kind      string `json:"tipo"`
	Variables string `json:"variables"`
	Cycles    int    `json:"ciclos"`
}

// var _ poller.History = (*DB)(nil) confirma en tiempo de compilacion que DB
// satisface la interfaz que internal/poller declara para su dependencia de
// persistencia (Heartbeat, RecordEvent, RecordEvidence, DetectGap). No hace
// falta declararlo del lado de poller -- la satisfaccion de interfaces en Go
// es estructural -- pero dejarlo aca, del lado que si puede importar el otro
// paquete sin formar un ciclo, avisa en el build si algun cambio de firma
// rompe silenciosamente el contrato.
var _ poller.History = (*DB)(nil)

type DB struct {
	sql *sql.DB

	// mu protege openID. El gateway corre una goroutine de poleo por equipo,
	// todas comparten esta *DB, y openID es un mapa compartido entre todas:
	// sin este lock, dos equipos abriendo/cerrando cortes en simultaneo
	// pueden pisarse el mapa y el runtime aborta el proceso entero con
	// "concurrent map writes" -- un corte de UN equipo tirando abajo el
	// poleo de todos.
	mu sync.Mutex
	// corte abierto por equipo
	openID map[string]int64
}

const schema = `
CREATE TABLE IF NOT EXISTS cortes (
  id INTEGER PRIMARY KEY, equipo TEXT NOT NULL, inicio TEXT NOT NULL,
  fin TEXT, tipo TEXT NOT NULL, variables TEXT, ciclos INTEGER
);
CREATE INDEX IF NOT EXISTS idx_cortes_equipo ON cortes(equipo, inicio);
CREATE TABLE IF NOT EXISTS evidencia (
  ts TEXT NOT NULL, equipo TEXT NOT NULL, ciclo INTEGER,
  mascara TEXT, valores TEXT
);
CREATE INDEX IF NOT EXISTS idx_evidencia_ts ON evidencia(equipo, ts);
CREATE TABLE IF NOT EXISTS estado (
  equipo TEXT PRIMARY KEY, last_ts TEXT, last_cycle INTEGER
);
`

func Open(path string) (*DB, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	// busy_timeout y journal_mode van en la cadena de conexion, no como
	// PRAGMA imperativo despues de abrir: modernc.org/sqlite aplica los
	// parametros de la DSN a CADA conexion fisica que abre (ver su
	// driver.go), no solo a la primera. Un PRAGMA suelto despues de Open()
	// solo alcanza a la conexion que estaba abierta en ese momento -- si la
	// capa de conexiones de database/sql llegara a descartarla y abrir una
	// nueva (por ejemplo tras un error), la nueva arrancaria sin
	// busy_timeout, silenciosamente. En la DSN, en cambio, es una propiedad
	// del COMO se abre, no de un paso extra que hay que acordarse de repetir.
	dsn := path + "?_busy_timeout=5000&_journal_mode=WAL"
	sq, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite solo admite un escritor genuino a la vez (aunque WAL deja leer
	// en paralelo). Los pollers arrancan en un bucle apretado (ver
	// runServe), asi que sus tickers quedan practicamente alineados y todos
	// terminan escribiendo (Heartbeat, RecordEvidence, RecordEvent) en el
	// mismo instante, ciclo tras ciclo. Con el pool por defecto de
	// database/sql, eso abre varias conexiones fisicas del mismo proceso que
	// compiten entre si por el lock de escritura y se devuelven "database is
	// locked" unas a otras -- medido: 65% de las escrituras perdidas con 6
	// equipos a 1 Hz. Limitar a una sola conexion fisica elimina esa
	// contencion entre conexiones del propio proceso (que era la mayoria del
	// problema medido) sin riesgo de bloqueo mutuo -- no hay una segunda
	// conexion con la que competir por el lock. Lo que queda -- contencion
	// con OTRO proceso, por ejemplo `sqlite3 met_history.db` abierto a mano
	// mientras el gateway corre -- es justamente lo que busy_timeout cubre.
	sq.SetMaxOpenConns(1)
	if _, err := sq.Exec(schema); err != nil {
		return nil, fmt.Errorf("creando el esquema: %w", err)
	}
	return &DB{sql: sq, openID: map[string]int64{}}, nil
}

func (db *DB) Close() error { return db.sql.Close() }

func iso(t time.Time) string { return t.Format(time.RFC3339) }

func (db *DB) Heartbeat(dev string, ts time.Time, cycle uint16) error {
	_, err := db.sql.Exec(
		`INSERT INTO estado (equipo, last_ts, last_cycle) VALUES (?, ?, ?)
		 ON CONFLICT(equipo) DO UPDATE SET last_ts=excluded.last_ts, last_cycle=excluded.last_cycle`,
		dev, iso(ts), cycle)
	return err
}

func (db *DB) LastHeartbeat(dev string) (time.Time, bool) {
	var s string
	if err := db.sql.QueryRow(`SELECT last_ts FROM estado WHERE equipo = ?`, dev).Scan(&s); err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// DetectGap registra, al arrancar, que el gateway estuvo caido. Ademas cierra
// cualquier corte que haya quedado abierto de la corrida anterior.
func (db *DB) DetectGap(dev string, now time.Time, threshold time.Duration) error {
	last, ok := db.LastHeartbeat(dev)
	if !ok {
		return nil
	}
	if _, err := db.sql.Exec(
		`UPDATE cortes SET fin = ? WHERE equipo = ? AND fin IS NULL`, iso(last), dev); err != nil {
		return err
	}
	if gap := now.Sub(last); gap > threshold {
		_, err := db.sql.Exec(
			`INSERT INTO cortes (equipo, inicio, fin, tipo, variables, ciclos)
			 VALUES (?, ?, ?, 'gateway', 'todas', 0)`, dev, iso(last), iso(now))
		return err
	}
	return nil
}

// RecordEvent persiste un evento de la maquina de cortes.
//
// Toda la funcion corre bajo un unico lock, no solo los accesos sueltos a
// openID: en OutageUpdated y OutageClosed la secuencia es leer el id
// abierto, decidir que hacer, y (en Closed) borrarlo del mapa -- eso es una
// seccion critica de punta a punta, no accesos independientes que alcance
// con proteger por separado. Serializar la funcion entera es ademas gratis
// en la practica: SQLite solo admite un escritor a la vez, asi que estas
// llamadas ya se serializaban en la base subyacente.
func (db *DB) RecordEvent(dev string, ev poller.Event) error {
	db.mu.Lock()
	defer db.mu.Unlock()

	switch ev.Kind {
	case poller.OutageOpened:
		kind := "parcial"
		if ev.Total {
			kind = "total"
		}
		res, err := db.sql.Exec(
			`INSERT INTO cortes (equipo, inicio, fin, tipo, variables, ciclos)
			 VALUES (?, ?, NULL, ?, ?, ?)`,
			dev, iso(ev.Start), kind, joinVars(ev.Vars), ev.Cycles)
		if err != nil {
			return err
		}
		// Si LastInsertId fallara y el error se descartara (como antes), id
		// quedaria en su cero-valor y db.openID[dev] apuntaria al corte
		// equivocado -- o a ninguno -- sin que nada lo avise: el cierre
		// posterior (OutageClosed) caeria en la rama de "cierre sin apertura
		// previa" de mas abajo, y el corte que SI se inserto en la base
		// quedaria para siempre sin `fin`, exactamente la evidencia que esta
		// tabla existe para no perder.
		id, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("no se pudo obtener el id del corte recien insertado: %w", err)
		}
		db.openID[dev] = id
		return nil

	case poller.OutageUpdated:
		id, ok := db.openID[dev]
		if !ok {
			// No deberia pasar en el flujo normal (la maquina de estados
			// siempre emite OutageOpened antes de un Updated), pero si
			// pasara no queremos perder el evento en silencio: sin este
			// log no habria ningun rastro para diagnosticarlo despues.
			slog.Warn("evento de corte descartado: actualizacion sin corte abierto previo",
				"equipo", dev, "evento", string(ev.Kind))
			return nil
		}
		kind := "parcial"
		if ev.Total {
			kind = "total"
		}
		_, err := db.sql.Exec(
			`UPDATE cortes SET variables = ?, ciclos = ?,
			 tipo = CASE WHEN tipo = 'total' THEN 'total' ELSE ? END WHERE id = ?`,
			joinVars(ev.Vars), ev.Cycles, kind, id)
		return err

	case poller.OutageClosed:
		id, ok := db.openID[dev]
		if !ok {
			// Idem OutageUpdated: cerrar un corte que no se abrio antes no
			// deberia pasar, pero si pasa tiene que quedar visible.
			slog.Warn("evento de corte descartado: cierre sin corte abierto previo",
				"equipo", dev, "evento", string(ev.Kind))
			return nil
		}
		delete(db.openID, dev)
		_, err := db.sql.Exec(`UPDATE cortes SET fin = ? WHERE id = ?`, iso(ev.End), id)
		return err

	case poller.Microcut:
		_, err := db.sql.Exec(
			`INSERT INTO cortes (equipo, inicio, fin, tipo, variables, ciclos)
			 VALUES (?, ?, ?, 'microcorte', ?, ?)`,
			dev, iso(ev.Start), iso(ev.End), joinVars(ev.Vars), ev.Cycles)
		return err
	}
	return nil
}

// RecordEvidence guarda la mascara CRUDA (sin gracia) a proposito: es lo que
// permite cuantificar los microcortes despues.
func (db *DB) RecordEvidence(dev string, ts time.Time, cycle uint16, mask []uint16, values map[string]float64) error {
	m, _ := json.Marshal(mask)
	v, _ := json.Marshal(values)
	_, err := db.sql.Exec(
		`INSERT INTO evidencia (ts, equipo, ciclo, mascara, valores) VALUES (?, ?, ?, ?, ?)`,
		iso(ts), dev, cycle, string(m), string(v))
	return err
}

func (db *DB) Outages(limit int) ([]Outage, error) {
	rows, err := db.sql.Query(
		`SELECT id, equipo, inicio, IFNULL(fin,''), tipo, IFNULL(variables,''), IFNULL(ciclos,0)
		 FROM cortes ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Outage
	for rows.Next() {
		var o Outage
		if err := rows.Scan(&o.ID, &o.Device, &o.Start, &o.End, &o.Kind, &o.Variables, &o.Cycles); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func joinVars(v []string) string {
	s := ""
	for i, n := range v {
		if i > 0 {
			s += ", "
		}
		s += n
	}
	return s
}
