package config

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

func validDevice(name string, unit byte, base, diag uint16) *device.Device {
	return &device.Device{
		Name:    name,
		Conn:    device.ConnConfig{Host: "192.0.2.1", Port: 502, Timeout: time.Second},
		Poll:    device.PollConfig{Interval: time.Second, Watchdog: time.Minute},
		Publish: device.PublishConfig{Unit: unit, Mode: device.Compact, Base: base, Diag: diag},
		Variables: []device.Variable{
			{Name: "a", FC: 3, Addr: 0, Type: device.Float32, Order: device.ABCD, Scale: 1},
		},
	}
}

func TestValidateDeviceOK(t *testing.T) {
	if err := ValidateDevice(validDevice("AMB", 1, 0, 30)); err != nil {
		t.Fatalf("un equipo valido no tiene que dar error: %v", err)
	}
}

func TestValidateRejectsWriteFunction(t *testing.T) {
	d := validDevice("AMB", 1, 0, 30)
	d.Variables[0].FC = 6 // write single register
	err := ValidateDevice(d)
	if err == nil || !strings.Contains(err.Error(), "escritura") {
		t.Fatalf("se esperaba rechazo de la funcion de escritura, hubo: %v", err)
	}
}

// El resto del codigo (device.isBitFunction, poller.decodeBlock, el
// servidor Modbus y el store) ya tratan fc=2 (entradas discretas) como
// espacio de bits legitimo -- offset_protocolo_bits las documenta
// explicitamente como cubiertas. Pero ValidateDevice todavia no las
// aceptaba: ningun YAML podia declarar una variable de ese tipo. Hoy es
// codigo muerto que hay que activar.
func TestValidateAcceptsDiscreteInputFunction(t *testing.T) {
	d := validDevice("AMB", 1, 0, 30)
	d.Variables[0].FC = 2
	d.Variables[0].Type = device.Bool
	if err := ValidateDevice(d); err != nil {
		t.Fatalf("fc=2 (entradas discretas) tiene que ser una funcion valida: %v", err)
	}
}

func TestValidateRejectsUnknownType(t *testing.T) {
	d := validDevice("AMB", 1, 0, 30)
	d.Variables[0].Type = "float64"
	if err := ValidateDevice(d); err == nil {
		t.Fatal("un tipo desconocido tiene que dar error")
	}
}

func TestValidateRejectsOverlappingDiagnostics(t *testing.T) {
	// Una variable float32 en base 0 ocupa 0-1; el diagnostico en 1 pisa.
	d := validDevice("AMB", 1, 0, 1)
	err := ValidateDevice(d)
	if err == nil || !strings.Contains(err.Error(), "diagn") {
		t.Fatalf("se esperaba deteccion de solapamiento, hubo: %v", err)
	}
}

func TestValidateSetDetectsCollisionBetweenDevices(t *testing.T) {
	// Dos equipos en el mismo unit con rangos que se pisan.
	a := validDevice("AMB", 1, 0, 30)
	b := validDevice("PROT", 1, 0, 40)
	err := ValidateSet([]*device.Device{a, b})
	if err == nil || !strings.Contains(err.Error(), "AMB") || !strings.Contains(err.Error(), "PROT") {
		t.Fatalf("se esperaba choque entre AMB y PROT, hubo: %v", err)
	}
}

func TestValidateSetAllowsSameUnitWithoutCollision(t *testing.T) {
	// Es el caso pedido: todo bajo el unit 1, con bases separadas.
	a := validDevice("AMB", 1, 0, 30)
	b := validDevice("PROT", 1, 100, 140)
	if err := ValidateSet([]*device.Device{a, b}); err != nil {
		t.Fatalf("compartir unit sin pisarse tiene que ser valido: %v", err)
	}
}

func TestValidateSetAllowsSameAddressesOnDifferentUnit(t *testing.T) {
	a := validDevice("AMB", 1, 0, 30)
	b := validDevice("PROT", 2, 0, 30)
	if err := ValidateSet([]*device.Device{a, b}); err != nil {
		t.Fatalf("unidades distintas no se pisan: %v", err)
	}
}

func TestValidateSetRejectsDuplicateNames(t *testing.T) {
	a := validDevice("AMB", 1, 0, 30)
	b := validDevice("AMB", 2, 0, 30)
	if err := ValidateSet([]*device.Device{a, b}); err == nil {
		t.Fatal("dos equipos con el mismo nombre tienen que dar error")
	}
}

// --- Choques en el espacio de coils entre equipos que comparten unit ---
//
// PublishedRange (arriba) ignora los bool a proposito: viven en el espacio
// de coils del store, separado del de holding registers. Pero ValidateSet
// nunca chequeaba ESE espacio: dos equipos con el mismo unit y coils en la
// misma direccion pasaban la validacion y en tiempo de ejecucion se pisaban
// en silencio -- el mismo mapa de coils del store, un valor perfectamente
// plausible tapando al otro. Con offsets por espacio (bits/registros) este
// caso quedo mucho mas alcanzable: antes un unico offset movia coils y
// registros juntos, ahora se numeran de forma independiente.
//
// coilDevice arma un equipo minimo con un solo coil, en modo espejo (para
// poder mover su direccion publicada con el offset de protocolo, igual que
// ejemplo-proteccion.yaml). diag va lejos de cualquier addr de coil de estos
// tests para que el choque de holding registers (ya cubierto arriba) no
// tape al de coils que cada test quiere ejercitar.
func coilDevice(name string, unit byte, coilAddr, diag uint16) *device.Device {
	return &device.Device{
		Name:    name,
		Conn:    device.ConnConfig{Host: "192.0.2.1", Port: 502, Timeout: time.Second},
		Poll:    device.PollConfig{Interval: time.Second, Watchdog: time.Minute},
		Publish: device.PublishConfig{Unit: unit, Mode: device.Mirror, Diag: diag},
		Variables: []device.Variable{
			{Name: "Coil", FC: 1, Addr: coilAddr, Type: device.Bool, Order: device.ABCD, Scale: 1},
		},
	}
}

func TestValidateSetDetectsCoilCollisionBetweenDevices(t *testing.T) {
	a := coilDevice("A", 1, 10, 100)
	b := coilDevice("B", 1, 10, 200) // mismo coil, distinto bloque de diagnostico
	err := ValidateSet([]*device.Device{a, b})
	if err == nil || !strings.Contains(err.Error(), "A") || !strings.Contains(err.Error(), "B") {
		t.Fatalf("se esperaba choque de coils entre A y B, hubo: %v", err)
	}
}

func TestValidateSetAllowsSeparateCoilsSameUnit(t *testing.T) {
	a := coilDevice("A", 1, 10, 100)
	b := coilDevice("B", 1, 20, 200)
	if err := ValidateSet([]*device.Device{a, b}); err != nil {
		t.Fatalf("coils en direcciones distintas no se tienen que pisar: %v", err)
	}
}

func TestValidateSetAllowsSameCoilAddressOnDifferentUnit(t *testing.T) {
	a := coilDevice("A", 1, 10, 100)
	b := coilDevice("B", 2, 10, 100) // mismo addr de coil, pero unit distinto: no compiten
	if err := ValidateSet([]*device.Device{a, b}); err != nil {
		t.Fatalf("unidades distintas no se pisan aunque el coil coincida: %v", err)
	}
}

// --- Validacion adicional: desborde silencioso de uint16(Addr + ProtocolOffset) ---
//
// PublishedRange y el bloque de diagnostico calculan la direccion real como
// uint16(int(v.Addr) + d.ProtocolOffset). Si esa suma con signo cae fuera de
// [0, 65535] antes de la conversion, el uint16 envuelve en silencio y el
// gateway termina leyendo (o publicando) un registro completamente distinto
// del que el YAML pretendia. ValidateDevice tiene que detectarlo con
// aritmetica de enteros, antes de que nadie haga esa conversion.

func TestValidateRejectsNegativeAddressAfterOffset(t *testing.T) {
	d := validDevice("AMB", 1, 0, 30)
	d.Variables[0].Name = "temperatura"
	d.Variables[0].Addr = 5
	d.ProtocolOffset = -40000
	err := ValidateDevice(d)
	if err == nil {
		t.Fatal("una direccion negativa tras aplicar el offset tiene que dar error")
	}
	if !strings.Contains(err.Error(), "temperatura") {
		t.Fatalf("el error tiene que nombrar la variable: %v", err)
	}
}

func TestValidateRejectsAddressOverflowAfterOffset(t *testing.T) {
	d := validDevice("AMB", 1, 0, 30)
	d.Variables[0].Name = "presion"
	d.Variables[0].Addr = 60000
	d.ProtocolOffset = 10000 // 60000 + 10000 = 70000, se pasa de 65535
	err := ValidateDevice(d)
	if err == nil {
		t.Fatal("una direccion mayor a 65535 tras aplicar el offset tiene que dar error")
	}
	if !strings.Contains(err.Error(), "presion") {
		t.Fatalf("el error tiene que nombrar la variable: %v", err)
	}
}

func TestValidateRejectsSecondRegisterOverflow(t *testing.T) {
	// Float32 ocupa 2 registros: la direccion base entra, pero el segundo
	// registro (base+1) se pasa de 65535.
	d := validDevice("AMB", 1, 0, 30)
	d.Variables[0].Name = "frecuencia"
	d.Variables[0].Type = device.Float32
	d.Variables[0].Addr = 65535
	d.ProtocolOffset = 0
	err := ValidateDevice(d)
	if err == nil {
		t.Fatal("una variable de 32 bits cuyo segundo registro se pasa de 65535 tiene que dar error")
	}
	if !strings.Contains(err.Error(), "frecuencia") {
		t.Fatalf("el error tiene que nombrar la variable: %v", err)
	}
}

func TestValidateAllowsLegitimateNegativeOffset(t *testing.T) {
	// Caso de uso normal: el fabricante documenta direcciones tipo 40001+ y
	// el offset de protocolo las baja al rango real del equipo.
	d := validDevice("AMB", 1, 0, 30)
	d.Variables[0].Addr = 40048
	d.ProtocolOffset = -40000
	if err := ValidateDevice(d); err != nil {
		t.Fatalf("un offset negativo legitimo que deja la direccion en rango no tiene que dar error: %v", err)
	}
}

// --- Validacion adicional: el desborde se tiene que detectar sea cual sea
// el offset que se le aplique a la variable (general, o el especifico de su
// espacio) ---

func TestValidateRejectsNegativeAddressAfterBitsOffset(t *testing.T) {
	d := validDevice("PROT", 1, 0, 30)
	d.Variables[0].Name = "EstadoDisyuntor"
	d.Variables[0].FC = 1
	d.Variables[0].Type = device.Bool
	d.Variables[0].Addr = 5
	bits := -40000
	d.BitsOffset = &bits
	err := ValidateDevice(d)
	if err == nil {
		t.Fatal("una direccion negativa tras aplicar el offset de bits tiene que dar error")
	}
	if !strings.Contains(err.Error(), "EstadoDisyuntor") {
		t.Fatalf("el error tiene que nombrar la variable: %v", err)
	}
}

func TestValidateRejectsAddressOverflowAfterRegistersOffset(t *testing.T) {
	d := validDevice("PROT", 1, 0, 30)
	d.Variables[0].Name = "presion"
	d.Variables[0].Addr = 60000
	regs := 10000 // 60000 + 10000 = 70000, se pasa de 65535
	d.RegistersOffset = &regs
	err := ValidateDevice(d)
	if err == nil {
		t.Fatal("una direccion mayor a 65535 tras aplicar el offset de registros tiene que dar error")
	}
	if !strings.Contains(err.Error(), "presion") {
		t.Fatalf("el error tiene que nombrar la variable: %v", err)
	}
}

// Un offset de bits fuera de rango no tiene que hacer que una variable de
// registros -- que sigue cayendo en el general, valido -- se rechace
// tambien: la resolucion es por variable, no un unico chequeo por equipo.
func TestValidateBitsOffsetDoesNotAffectRegistersVariable(t *testing.T) {
	d := validDevice("PROT", 1, 0, 30)
	d.Variables[0].FC = 3 // holding, cae al general (0), valido
	bits := -40000        // fuera de rango si se aplicara a Addr=0, pero no le corresponde
	d.BitsOffset = &bits
	if err := ValidateDevice(d); err != nil {
		t.Fatalf("un offset de bits invalido no tiene que afectar a una variable de registros: %v", err)
	}
}

// --- Validacion adicional (Important de la revision): las direcciones
// PUBLICADAS tampoco se validaban -- ni la base del modo compacto ni el
// bloque de diagnostico. Lo de arriba valida la direccion de LECTURA
// (Addr + offset de protocolo); esto es la otra mitad. ---

// Repro exacto del hallazgo: una base compacta de 65530 con cuatro
// variables de 32 bits (8 registros en total) pasaba la validacion antes
// del fix, y la cuarta variable terminaba publicando en la direccion 0 (el
// desborde de uint16 envuelto en silencio).
func TestValidateRejectsCompactBaseOverflow(t *testing.T) {
	d := validDevice("AMB", 1, 65530, 30)
	d.Variables = []device.Variable{
		{Name: "a", FC: 3, Addr: 0, Type: device.Float32, Order: device.ABCD, Scale: 1},
		{Name: "b", FC: 3, Addr: 2, Type: device.Float32, Order: device.ABCD, Scale: 1},
		{Name: "c", FC: 3, Addr: 4, Type: device.Float32, Order: device.ABCD, Scale: 1},
		{Name: "d", FC: 3, Addr: 6, Type: device.Float32, Order: device.ABCD, Scale: 1},
	}
	err := ValidateDevice(d)
	if err == nil {
		t.Fatal("una base compacta de 65530 con 4 variables de 32 bits (8 registros) tiene que dar error")
	}
	if !strings.Contains(err.Error(), "publicar.base") {
		t.Fatalf("el error tiene que nombrar publicar.base (el campo a corregir): %v", err)
	}
}

// Repro exacto del hallazgo: un bloque de diagnostico en 65535 con
// variables de sobra para que diagRegs no de cero pasaba la validacion,
// envolvia, y el propio desborde de diagHi (menor que diagLo) derrotaba el
// chequeo de solapamiento con las variables publicadas en la base 0 --
// registros de diagnostico escritos encima de datos de proceso, en
// silencio y con valores plausibles.
func TestValidateRejectsDiagnosticBlockOverflow(t *testing.T) {
	d := validDevice("AMB", 1, 0, 65535)
	d.Variables = nil
	for i := 0; i < 20; i++ {
		d.Variables = append(d.Variables, device.Variable{
			Name: fmt.Sprintf("v%d", i), FC: 3, Addr: uint16(i * 2),
			Type: device.Float32, Order: device.ABCD, Scale: 1,
		})
	}
	err := ValidateDevice(d)
	if err == nil {
		t.Fatal("un bloque de diagnostico en 65535 (con variables de sobra para que diagRegs no " +
			"de cero) tiene que dar error")
	}
	if !strings.Contains(err.Error(), "publicar.diagnostico") {
		t.Fatalf("el error tiene que nombrar publicar.diagnostico (el campo a corregir): %v", err)
	}
}

// Caso legitimo cerca del limite: una base compacta que termina JUSTO en el
// ultimo registro valido (65535) no tiene que dar error -- la validacion
// nueva no puede ser mas estricta que el rango real de Modbus.
func TestValidateAllowsCompactBaseEndingExactlyAtLimit(t *testing.T) {
	d := validDevice("AMB", 1, 65534, 0) // diagnostico en 0, lejos, para no interferir
	d.Variables = []device.Variable{
		{Name: "a", FC: 3, Addr: 0, Type: device.Float32, Order: device.ABCD, Scale: 1},
	}
	if err := ValidateDevice(d); err != nil {
		t.Fatalf("una base compacta de 65534 con una sola variable de 32 bits (termina justo en "+
			"65535, el ultimo registro valido) no tiene que dar error: %v", err)
	}
}

// --- Hallazgo de la re-revision: PublishedRange/PublishedCoilRange (usadas
// por ValidateSet para detectar choques ENTRE equipos) todavia calculaban en
// aritmetica de uint16, igual que el chequeo de solapamiento diagnostico
// tenia antes de arreglarse. El bug no es latente: dos equipos, cada uno
// valido por separado, pueden pasar ValidateSet sin que el choque real entre
// ellos se detecte. ---

// Repro exacto del hallazgo: dos equipos en modo espejo, mismo unit, cada
// uno publicando una variable Float32 en la direccion 65534 (ocupa
// 65534-65535, el limite exacto del espacio de direcciones). Los dos pasan
// ValidateDevice por separado (la variable individual esta perfectamente en
// rango). Pero PublishedRange, en aritmetica de uint16, calculaba
// a+registros = 65536 que envuelve a 0 -- la variable en 65534
// desaparecia del rango calculado por completo (65534 quedaba MAYOR que el
// hi calculado, asi que max16 se quedaba con el hi anterior, el del bloque
// de diagnostico) -- y ValidateSet no veia el choque real: los dos equipos
// intentan publicar exactamente la misma variable en la misma direccion.
func TestValidateSetDetectsCollisionMaskedByRangeOverflow(t *testing.T) {
	a := &device.Device{
		Name:    "A",
		Conn:    device.ConnConfig{Host: "192.0.2.1", Port: 502, Timeout: time.Second},
		Poll:    device.PollConfig{Interval: time.Second, Watchdog: time.Minute},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Mirror, Diag: 100},
		Variables: []device.Variable{
			{Name: "x", FC: 3, Addr: 65534, Type: device.Float32, Order: device.ABCD, Scale: 1},
		},
	}
	b := &device.Device{
		Name:    "B",
		Conn:    device.ConnConfig{Host: "192.0.2.2", Port: 502, Timeout: time.Second},
		Poll:    device.PollConfig{Interval: time.Second, Watchdog: time.Minute},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Mirror, Diag: 200},
		Variables: []device.Variable{
			{Name: "y", FC: 3, Addr: 65534, Type: device.Float32, Order: device.ABCD, Scale: 1},
		},
	}
	if err := ValidateDevice(a); err != nil {
		t.Fatalf("A tiene que pasar la validacion individual: %v", err)
	}
	if err := ValidateDevice(b); err != nil {
		t.Fatalf("B tiene que pasar la validacion individual: %v", err)
	}
	err := ValidateSet([]*device.Device{a, b})
	if err == nil {
		t.Fatal("A y B publican la misma variable en la misma direccion (65534-65535): " +
			"ValidateSet tiene que detectar el choque")
	}
	if !strings.Contains(err.Error(), "A") || !strings.Contains(err.Error(), "B") {
		t.Fatalf("el error tiene que nombrar los dos equipos: %v", err)
	}
}

// El mismo repro, en el espacio de coils: PublishedCoilRange tiene la misma
// aritmetica que PublishedRange, con el mismo riesgo de desborde en el
// limite (65535 + 1 = 65536).
func TestValidateSetDetectsCoilCollisionMaskedByRangeOverflow(t *testing.T) {
	a := &device.Device{
		Name:    "A",
		Conn:    device.ConnConfig{Host: "192.0.2.1", Port: 502, Timeout: time.Second},
		Poll:    device.PollConfig{Interval: time.Second, Watchdog: time.Minute},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Mirror, Diag: 100},
		Variables: []device.Variable{
			{Name: "coilX", FC: 1, Addr: 65535, Type: device.Bool, Order: device.ABCD, Scale: 1},
		},
	}
	b := &device.Device{
		Name:    "B",
		Conn:    device.ConnConfig{Host: "192.0.2.2", Port: 502, Timeout: time.Second},
		Poll:    device.PollConfig{Interval: time.Second, Watchdog: time.Minute},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Mirror, Diag: 200},
		Variables: []device.Variable{
			{Name: "coilY", FC: 1, Addr: 65535, Type: device.Bool, Order: device.ABCD, Scale: 1},
		},
	}
	if err := ValidateDevice(a); err != nil {
		t.Fatalf("A tiene que pasar la validacion individual: %v", err)
	}
	if err := ValidateDevice(b); err != nil {
		t.Fatalf("B tiene que pasar la validacion individual: %v", err)
	}
	err := ValidateSet([]*device.Device{a, b})
	if err == nil {
		t.Fatal("A y B publican el mismo coil en la misma direccion (65535): " +
			"ValidateSet tiene que detectar el choque")
	}
	if !strings.Contains(err.Error(), "A") || !strings.Contains(err.Error(), "B") {
		t.Fatalf("el error tiene que nombrar los dos equipos: %v", err)
	}
}
