// Package web sirve el panel y la API de diagnostico.
package web

import (
	"embed"
	"encoding/json"
	"html/template"
	"net/http"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/history"
	"github.com/juanandresdavila/modbus-mapper/internal/poller"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
)

//go:embed templates/*.html
var templatesFS embed.FS

type Server struct {
	store   *store.Store
	db      *history.DB
	pollers map[string]*poller.Poller
	tpl     *template.Template
}

func New(st *store.Store, db *history.DB, pollers map[string]*poller.Poller) *Server {
	return &Server{
		store:   st,
		db:      db,
		pollers: pollers,
		tpl:     template.Must(template.ParseFS(templatesFS, "templates/*.html")),
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/values", s.apiValues)
	mux.HandleFunc("GET /api/salud", s.apiHealth)
	mux.HandleFunc("GET /api/cortes", s.apiOutages)
	mux.HandleFunc("GET /cortes", s.page("cortes.html"))
	mux.HandleFunc("GET /{$}", s.page("index.html"))
	return mux
}

func (s *Server) page(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := s.tpl.ExecuteTemplate(w, name, nil); err != nil {
			http.Error(w, err.Error(), 500)
		}
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func (s *Server) apiValues(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	for _, name := range s.store.Devices() {
		snap := s.store.Snapshot(name)
		item := map[string]any{
			"valores": snap.Values,
			"ciclo":   snap.Cycle,
			"epoch":   snap.Epoch,
			"estado":  snap.Status,
			"fallas":  snap.Failed,
		}
		if p := s.pollers[name]; p != nil {
			item["stats"] = p.Stats()
		}
		out[name] = item
	}
	writeJSON(w, out)
}

// apiHealth existe para que un chequeo externo (alertas, monitoreo) no
// dependa de que el SCADA lo detecte por su cuenta: alcanza con pegarle a
// este endpoint para saber si algo dejo de actualizarse.
func (s *Server) apiHealth(w http.ResponseWriter, r *http.Request) {
	now := time.Now().Unix()
	out := []map[string]any{}
	for _, name := range s.store.Devices() {
		snap := s.store.Snapshot(name)
		// Epoch en cero es el centinela de "todavia no se publico ningun
		// ciclo" (el cero-valor de Snapshot, antes del primer Update). Sin
		// este chequeo, ese mismo cero-valor coincide con Status ==
		// StatusOK y un equipo que jamas respondio se reportaria sano: el
		// caso mas grave para un chequeo externo que depende de este
		// endpoint para enterarse de que algo dejo (o nunca empezo) de
		// responder.
		haveData := snap.Epoch > 0
		age := int64(-1)
		if haveData {
			age = now - snap.Epoch
		}
		item := map[string]any{
			"equipo":      name,
			"estado":      snap.Status,
			"datos_ok":    haveData && snap.Status == store.StatusOK,
			"edad_dato_s": age,
			"ciclo":       snap.Cycle,
			"fallas":      snap.Failed,
		}
		if p := s.pollers[name]; p != nil {
			item["reconexiones"] = p.Stats().Reconnects
		}
		out = append(out, item)
	}
	writeJSON(w, out)
}

func (s *Server) apiOutages(w http.ResponseWriter, r *http.Request) {
	outs, err := s.db.Outages(200)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if outs == nil {
		outs = []history.Outage{}
	}
	writeJSON(w, map[string]any{"cortes": outs})
}
