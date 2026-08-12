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
	FC      byte   // 1 (coils), 3 (holding) o 4 (input)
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
	Name           string
	Description    string
	Conn           ConnConfig
	Poll           PollConfig
	Publish        PublishConfig
	ProtocolOffset int
	Variables      []Variable
}

// Addr devuelve la direccion de red del equipo.
func (d *Device) Addr() string {
	return net.JoinHostPort(d.Conn.Host, strconv.Itoa(d.Conn.Port))
}
