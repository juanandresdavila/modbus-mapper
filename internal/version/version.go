// Package version expone la version del binario, inyectable al compilar.
package version

// El Makefile lo pisa con -ldflags. Si se renombra esta variable hay que
// actualizar tambien la ruta del -ldflags, o la inyeccion falla en silencio:
// el binario compila igual y reporta "dev" para siempre.
var value = "dev"

func String() string { return value }
