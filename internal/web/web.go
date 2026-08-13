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
			// epoch es el latido del gateway (se actualiza todos los ciclos,
			// haya traido dato bueno o no); epoch_dato_ok es el epoch del
			// ULTIMO ciclo con al menos una lectura buena, y es lo que se
			// congela cuando un equipo deja de responder aunque el poller
			// siga vivo. Las dos se exponen, separadas y rotuladas, porque
			// son senales distintas -- ver Snapshot.Epoch/.LastGoodEpoch en
			// internal/store y el panel (templates/index.html), que las usa
			// para mostrar "latido" y "edad del dato" como dos cosas
			// distintas en vez de confundirlas bajo un solo numero.
			"epoch":         snap.Epoch,
			"epoch_dato_ok": snap.LastGoodEpoch,
			"estado":        snap.Status,
			"fallas":        snap.Failed,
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
		// edad_dato_s se mide contra LastGoodEpoch, NO contra Epoch: Epoch
		// es el latido (se actualiza todos los ciclos, hayan traido dato o
		// no) y con un equipo caido mientras el gateway sigue poleando eso
		// dejaria la edad clavada cerca de cero para siempre -- justo lo
		// contrario de lo que este endpoint tiene que avisar. LastGoodEpoch
		// solo avanza en un ciclo con al menos una lectura buena, asi que
		// se congela apenas el equipo deja de responder y la edad crece de
		// verdad. El centinela -1 es el mismo: mientras no haya habido
		// NINGUNA lectura buena todavia, no hay antiguedad que reportar.
		age := int64(-1)
		if snap.LastGoodEpoch > 0 {
			age = now - snap.LastGoodEpoch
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
