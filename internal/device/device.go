package device

import (
	"net"
	"strconv"
	"time"
)

// Range es el rango plausible de una variable testigo.
type Range struct {
	Min float64
	Max float64
}

// Variable es una medida a leer de un equipo.
type Variable struct {
	Name    string
	Unit    byte   // esclavo Modbus; si es 0 se usa el del equipo
	FC      byte   // 1 (coils), 2 (entradas discretas), 3 (holding) o 4 (input)
	Addr    uint16 // direccion tal como la da el fabricante
	Type    DataType
	Order   ByteOrder
	Scale   float64
	Units   string
	Witness *Range // si esta, cada lectura tiene que caer adentro (ver internal/poller)
}

type ConnConfig struct {
	Host              string
	Port              int
	Timeout           time.Duration
	Retries           int
	MaxConnsPerMinute int
	BackoffInitial    time.Duration
	BackoffMax        time.Duration
}

type PollConfig struct {
	Interval time.Duration
	Grace    time.Duration
	Watchdog time.Duration
}

// PublishMode es como se reasignan las direcciones al publicar.
type PublishMode string

const (
	// Compact reasigna todo contiguo desde Base, en el orden de la lista.
	Compact PublishMode = "compacto"
	// Mirror conserva la direccion original del equipo.
	Mirror PublishMode = "espejo"
)

type PublishConfig struct {
	Unit byte
	Mode PublishMode
	Base uint16
	Diag uint16
}

type Device struct {
	Name        string
	Description string
	Conn        ConnConfig
	Poll        PollConfig
	Publish     PublishConfig
	// ProtocolOffset es el desplazamiento general: el valor por defecto para
	// los dos espacios de direcciones cuando el equipo no necesita
	// distinguirlos. BitsOffset y RegistersOffset, si estan declarados,
	// pisan al general para su espacio -- ver OffsetFor.
	ProtocolOffset  int
	BitsOffset      *int
	RegistersOffset *int
	Variables       []Variable
}

// Addr devuelve la direccion de red del equipo.
func (d *Device) Addr() string {
	return net.JoinHostPort(d.Conn.Host, strconv.Itoa(d.Conn.Port))
}

// isBitFunction distingue el espacio de bits (coils fc=1, entradas discretas
// fc=2) del espacio de registros (holding fc=3, input fc=4). Son dos
// espacios de direcciones completamente distintos en Modbus -- la
// convencion Modicon clasica los numera con prefijos separados (0xxxx/1xxxx
// contra 3xxxx/4xxxx) -- y un equipo real puede necesitar un desplazamiento
// de protocolo distinto para cada uno.
func isBitFunction(fc byte) bool {
	return fc == 1 || fc == 2
}

// OffsetFor devuelve el desplazamiento de protocolo que le corresponde a v,
// segun el espacio de direcciones de su funcion Modbus. Si el equipo no
// declaro un offset especifico para ese espacio, cae al general
// (ProtocolOffset): es lo que hace que un equipo que solo declara
// offset_protocolo -- todos los que existian antes de que estos dos campos
// existieran -- se siga comportando exactamente igual.
//
// Es el unico lugar donde se resuelve esta regla: internal/config,
// internal/poller e internal/store la consultan en vez de repetir el
// calculo cada uno por su cuenta, que es exactamente como tres lugares
// terminan desincronizados.
func (d *Device) OffsetFor(v Variable) int {
	if isBitFunction(v.FC) {
		if d.BitsOffset != nil {
			return *d.BitsOffset
		}
		return d.ProtocolOffset
	}
	if d.RegistersOffset != nil {
		return *d.RegistersOffset
	}
	return d.ProtocolOffset
}
