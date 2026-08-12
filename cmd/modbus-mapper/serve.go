package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/config"
	"github.com/juanandresdavila/modbus-mapper/internal/history"
	"github.com/juanandresdavila/modbus-mapper/internal/mbtcp"
	"github.com/juanandresdavila/modbus-mapper/internal/poller"
	"github.com/juanandresdavila/modbus-mapper/internal/store"
)

// runServe carga los equipos, levanta un poller por equipo y sirve el mapa
// unificado por Modbus TCP (solo lectura) y por HTTP, hasta que el proceso
// reciba SIGINT/SIGTERM.
func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	devicesDir := fs.String("equipos", "equipos", "directorio con las definiciones YAML")
	listenPort := fs.Int("listen-port", 5020, "puerto del servidor Modbus (solo lectura)")
	httpPort := fs.Int("http-port", 8080, "puerto del panel HTTP")
	dbPath := fs.String("db", "data/modbus_mapper.db", "ruta de la base SQLite")
	if err := fs.Parse(args); err != nil {
		return err
	}

	devs, err := config.LoadDir(*devicesDir)
	if err != nil {
		return fmt.Errorf("configuracion invalida: %w", err)
	}
	slog.Info("equipos cargados", "cantidad", len(devs))
	for _, d := range devs {
		slog.Info("equipo", "nombre", d.Name, "addr", d.Addr(),
			"variables", len(d.Variables), "unit_publicado", d.Publish.Unit, "modo", d.Publish.Mode)
	}

	db, err := history.Open(*dbPath)
	if err != nil {
		return fmt.Errorf("abriendo la base: %w", err)
	}
	defer db.Close()

	// st es el datastore unificado en memoria. Cada equipo arranca ahi
	// publicado como Unreachable (no en el cero-valor de Status, que
	// coincide con StatusOK) hasta que su poller complete el primer ciclo:
	// ver internal/store.New.
	st := store.New(devs)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// db satisface poller.History por tipo concreto (*history.DB), nunca por
	// una interfaz que podria esconder un puntero nulo: history.Open() o
	// devuelve un *DB utilizable o un error que ya cortamos arriba, asi que
	// nunca llega aca un db == nil envuelto en la interfaz. Si este flag
	// pasara a ser opcional en el futuro (permitir correr sin persistencia,
	// por ejemplo), hay que armar la interfaz con un valor explicito segun
	// corresponda -- nunca pasar un *history.DB nulo a poller.New: una
	// interfaz que envuelve un puntero tipado nulo no es una interfaz nula,
	// y cualquier "¿me pasaron base?" de poller le mentiria a quien lo
	// llame.
	pollers := map[string]*poller.Poller{}
	for _, d := range devs {
		p := poller.New(d, st, db)
		pollers[d.Name] = p
		go p.Run(ctx)
	}

	mbLn, err := net.Listen("tcp", fmt.Sprintf(":%d", *listenPort))
	if err != nil {
		return fmt.Errorf("puerto Modbus %d: %w", *listenPort, err)
	}
	mbSrv := mbtcp.NewServer(st)
	go func() {
		slog.Info("servidor Modbus escuchando (SOLO LECTURA)", "addr", mbLn.Addr())
		if err := mbSrv.Serve(mbLn); err != nil {
			slog.Error("el servidor Modbus termino", "err", err)
		}
	}()
	// Cierre en defer, no al final de la funcion: cualquier retorno de aca en
	// adelante (incluido el error del puerto HTTP, mas abajo) tiene que
	// cerrar el servidor Modbus, no solo el camino de apagado normal.
	defer stopModbusServer(mbSrv, mbLn)

	httpLn, err := net.Listen("tcp", fmt.Sprintf(":%d", *httpPort))
	if err != nil {
		return fmt.Errorf("puerto HTTP %d: %w", *httpPort, err)
	}
	websrv := &http.Server{Handler: newWebHandler(st, db, pollers)}
	go func() {
		slog.Info("panel HTTP escuchando", "addr", httpLn.Addr())
		if err := websrv.Serve(httpLn); err != nil && err != http.ErrServerClosed {
			slog.Error("el servidor HTTP termino", "err", err)
		}
	}()

	<-ctx.Done()
	slog.Info("cerrando")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := websrv.Shutdown(shutdownCtx); err != nil {
		slog.Error("fallo el apagado del servidor HTTP", "err", err)
	}
	return nil
}

// stopModbusServer cierra el servidor Modbus a salvo de la carrera entre
// arranque y apagado.
//
// srv.Serve(ln) corre en su propia goroutine y registra el listener recien
// como primera linea de Serve(); no hay garantia de que ya haya llegado a
// esa linea cuando se decide cerrar. Si srv.Close() corre antes de que eso
// pase, su listener interno todavia es nil: Close() no cierra nada (y aun
// asi informa exito), y cuando Serve() por fin arranca deja el Accept()
// bloqueado para siempre sobre un listener que ya nadie va a cerrar --
// exactamente el mismo listener que el llamador ya tiene en la mano. Cerrar
// ln directamente ademas de llamar a srv.Close() garantiza que el Accept()
// se desbloquee sin importar en que orden se haya dado la carrera.
func stopModbusServer(srv *mbtcp.Server, ln net.Listener) {
	srv.Close()
	ln.Close()
}

func init() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
}
