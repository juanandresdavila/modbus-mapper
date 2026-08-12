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
	"os"
	"path/filepath"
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

type DB struct {
	sql *sql.DB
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
	sq, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	if _, err := sq.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		return nil, err
	}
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

func (db *DB) RecordEvent(dev string, ev poller.Event) error {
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
		id, _ := res.LastInsertId()
		db.openID[dev] = id
		return nil

	case poller.OutageUpdated:
		id, ok := db.openID[dev]
		if !ok {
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
