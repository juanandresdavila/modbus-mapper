// Command modbus-mapper: gateway Modbus TCP multiequipo, de solo lectura.
package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"

	"github.com/juanandresdavila/modbus-mapper/internal/history"
	"github.com/juanandresdavila/modbus-mapper/internal/poller"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
	"github.com/juanandresdavila/modbus-mapper/internal/version"
	"github.com/juanandresdavila/modbus-mapper/internal/web"
)

func main() {
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "uso: modbus-mapper <comando> [opciones]\n\ncomandos:\n"+
			"  serve    polea los equipos y publica el mapa unificado\n"+
			"  version  muestra la version\n")
	}
	if len(os.Args) < 2 {
		flag.Usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println(version.String())
	case "serve":
		if err := runServe(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
	default:
		flag.Usage()
		os.Exit(2)
	}
}

// newWebHandler arma el panel HTTP y su API de diagnostico sobre el
// datastore y la base compartidos con los pollers.
func newWebHandler(st *store.Store, db *history.DB, pollers map[string]*poller.Poller) http.Handler {
	return web.New(st, db, pollers).Handler()
}
