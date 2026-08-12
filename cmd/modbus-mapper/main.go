// Command modbus-mapper: gateway Modbus TCP multiequipo, de solo lectura.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/juanandresdavila/modbus-mapper/internal/version"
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
		fmt.Fprintln(os.Stderr, "serve todavía no implementado")
		os.Exit(1)
	default:
		flag.Usage()
		os.Exit(2)
	}
}
