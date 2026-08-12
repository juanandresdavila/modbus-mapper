package config

import (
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
