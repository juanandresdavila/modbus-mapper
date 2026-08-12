package store

import (
	"sync"
	"testing"
	"time"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

// ambientDevice es el equipo de ejemplo chico: pocas variables, mezcla de
// enteros con escala y float32, varios esclavos internos, publicacion
// compacta.
func ambientDevice() *device.Device {
	d := &device.Device{
		Name:    "AMB",
		Conn:    device.ConnConfig{Host: "h", Port: 502, Timeout: time.Second},
		Poll:    device.PollConfig{Interval: time.Second},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Compact, Base: 0, Diag: 10},
	}
	names := []string{"TempExterior", "Humedad", "Irradiancia", "Presion", "VelocidadViento"}
	for _, n := range names {
		d.Variables = append(d.Variables, device.Variable{
			Name: n, FC: 3, Type: device.Float32, Order: device.ABCD, Scale: 1,
		})
	}
	return d
}

// El layout publicado es un contrato: si una direccion ya publicada se mueve,
// cualquier cliente que ya la este leyendo se rompe en silencio.
func TestCompactLayoutIsAContract(t *testing.T) {
	d := ambientDevice()
	s := New([]*device.Device{d})
	s.Update("AMB", map[string]float64{"Irradiancia": 812.5, "VelocidadViento": 4.25}, []uint16{0x1F}, 7, 1755000000, StatusOK)

	// Irradiancia es la tercera variable: addr 4.
	regs, ok := s.ReadHolding(1, 4, 2)
	if !ok {
		t.Fatal("no se pudo leer la direccion 4")
	}
	if got := decodeF32(regs); got != 812.5 {
		t.Fatalf("Irradiancia tiene que estar en la direccion 4, hubo %v", got)
	}
	// VelocidadViento es la quinta: addr 8.
	regs, _ = s.ReadHolding(1, 8, 2)
	if got := decodeF32(regs); got != 4.25 {
		t.Fatalf("VelocidadViento tiene que estar en la direccion 8, hubo %v", got)
	}
	// Diagnostico: epoch en 10-11, mascara en 12, ciclo en 13.
	regs, _ = s.ReadHolding(1, 10, 4)
	epoch := int64(regs[0])<<16 | int64(regs[1])
	if epoch != 1755000000 {
		t.Fatalf("el epoch tiene que estar en 10-11, hubo %d", epoch)
	}
	if regs[2] != 0x1F {
		t.Fatalf("la mascara tiene que estar en 12, hubo 0x%X", regs[2])
	}
	if regs[3] != 7 {
		t.Fatalf("el ciclo tiene que estar en 13, hubo %d", regs[3])
	}
}

func TestNewDiagnosticFields(t *testing.T) {
	s := New([]*device.Device{ambientDevice()})
	s.Update("AMB", nil, []uint16{0x1B}, 1, 1, StatusPartial)
	regs, _ := s.ReadHolding(1, 14, 2)
	if regs[0] != 1 {
		t.Fatalf("la cantidad de fallas va en 14, hubo %d", regs[0])
	}
	if Status(regs[1]) != StatusPartial {
		t.Fatalf("el estado va en 15, hubo %d", regs[1])
	}
}

func TestRetainedValues(t *testing.T) {
	s := New([]*device.Device{ambientDevice()})
	s.Update("AMB", map[string]float64{"TempExterior": 25.5}, []uint16{0x1F}, 1, 1, StatusOK)
	// Un ciclo con falla no manda TempExterior: se tiene que conservar el ultimo valor.
	s.Update("AMB", nil, []uint16{0x1E}, 2, 2, StatusPartial)
	regs, _ := s.ReadHolding(1, 0, 2) // TempExterior es la primera variable: addr 0
	if got := decodeF32(regs); got != 25.5 {
		t.Fatalf("se tenia que retener 25.5, hubo %v", got)
	}
}

func TestReadOutOfRange(t *testing.T) {
	s := New([]*device.Device{ambientDevice()})
	if _, ok := s.ReadHolding(9, 0, 2); ok {
		t.Fatal("un unit inexistente no puede devolver ok")
	}
	if _, ok := s.ReadHolding(1, 60000, 2); ok {
		t.Fatal("una direccion no mapeada no puede devolver ok")
	}
}

func TestCoilsInMirrorMode(t *testing.T) {
	d := &device.Device{
		Name:    "PROT",
		Conn:    device.ConnConfig{Host: "h", Port: 502},
		Poll:    device.PollConfig{Interval: time.Second},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Mirror, Diag: 41000},
		Variables: []device.Variable{
			{Name: "EstadoDisyuntor", FC: 1, Addr: 10, Type: device.Bool, Order: device.ABCD, Scale: 1},
		},
	}
	s := New([]*device.Device{d})
	s.Update("PROT", map[string]float64{"EstadoDisyuntor": 1}, []uint16{1}, 1, 1, StatusOK)
	bits, ok := s.ReadCoils(1, 10, 1)
	if !ok || !bits[0] {
		t.Fatalf("el coil tiene que publicarse en su direccion original: ok=%v bits=%v", ok, bits)
	}
}

// TestConcurrentAccess ejercita el patron real de uso: un poller escribe con
// Update mientras el servidor Modbus, el panel HTTP y la historia leen al
// mismo tiempo. Los demas tests corren en un solo goroutine y no le dan a
// -race nada que vigilar; este si.
func TestConcurrentAccess(t *testing.T) {
	d := ambientDevice()
	s := New([]*device.Device{d})

	const iter = 200
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iter; i++ {
			s.Update("AMB", map[string]float64{
				"TempExterior": float64(i),
				"Irradiancia":  float64(i) * 2,
			}, []uint16{0x1F}, uint16(i), int64(i), StatusOK)
		}
	}()

	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iter; i++ {
				s.Snapshot("AMB")
				s.ReadHolding(1, 0, 2)
				s.ReadHolding(1, 10, 4)
			}
		}()
	}
	wg.Wait()
}

func decodeF32(regs []uint16) float64 {
	v, _ := device.Decode(device.Float32, device.ABCD,
		[]byte{byte(regs[0] >> 8), byte(regs[0]), byte(regs[1] >> 8), byte(regs[1])}, 1)
	return v
}
