package store

import (
	"fmt"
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

// manyVarsDevice tiene mas de 16 variables: la mascara de validez necesita
// mas de una palabra de 16 bits (dos, en este caso), que es el caso que
// dispara el bug de mascaras cortas.
func manyVarsDevice() *device.Device {
	d := &device.Device{
		Name:    "GRID",
		Conn:    device.ConnConfig{Host: "h", Port: 502, Timeout: time.Second},
		Poll:    device.PollConfig{Interval: time.Second},
		Publish: device.PublishConfig{Unit: 1, Mode: device.Compact, Base: 0, Diag: 40},
	}
	for i := 0; i < 20; i++ {
		d.Variables = append(d.Variables, device.Variable{
			Name: fmt.Sprintf("V%d", i), FC: 3, Type: device.Float32, Order: device.ABCD, Scale: 1,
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
	// El bloque de diagnostico de ambientDevice ocupa 10-15 (Diag=10, 6
	// registros); 16 en adelante no esta mapeado. Un rango que arranca
	// mapeado (14) pero se sale del mapa a mitad de camino (16, 17) tiene
	// que fallar entero, no devolver los dos primeros registros y listo.
	if _, ok := s.ReadHolding(1, 14, 4); ok {
		t.Fatal("un rango que empieza mapeado pero se sale del mapa no puede devolver ok")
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

// Un equipo que solo declara el offset general tiene que aplicarlo igual a
// coils y a holding registers en modo espejo -- el comportamiento de
// siempre, antes de que existieran los offsets por espacio.
func TestMirrorModeGeneralOffsetAppliesToBothSpaces(t *testing.T) {
	d := &device.Device{
		Name:           "PROT",
		Conn:           device.ConnConfig{Host: "h", Port: 502},
		Poll:           device.PollConfig{Interval: time.Second},
		Publish:        device.PublishConfig{Unit: 1, Mode: device.Mirror, Diag: 41000},
		ProtocolOffset: -40000,
		Variables: []device.Variable{
			{Name: "Coil1", FC: 1, Addr: 40010, Type: device.Bool, Order: device.ABCD, Scale: 1},
			{Name: "Reg1", FC: 3, Addr: 40048, Type: device.Float32, Order: device.ABCD, Scale: 1},
		},
	}
	s := New([]*device.Device{d})
	s.Update("PROT", map[string]float64{"Coil1": 1, "Reg1": 7}, []uint16{0b11}, 1, 1, StatusOK)

	bits, ok := s.ReadCoils(1, 10, 1) // 40010 - 40000
	if !ok || !bits[0] {
		t.Fatalf("el coil, con solo offset general, tiene que caer en 10: ok=%v bits=%v", ok, bits)
	}
	// Todo se publica como Float32 (dos registros), sea cual sea el tipo de
	// origen: ver "Reglas de dominio" en CLAUDE.md.
	regs, ok := s.ReadHolding(1, 48, 2) // 40048 - 40000
	if !ok || decodeF32(regs) != 7 {
		t.Fatalf("el holding register, con solo offset general, tiene que caer en 48: ok=%v regs=%v", ok, regs)
	}
}

// Con offsets especificos por espacio, cada uno se aplica al suyo: el coil
// no usa el offset de registros ni viceversa.
func TestMirrorModeUsesDifferentOffsetPerSpace(t *testing.T) {
	bits := -1
	regs := -40000
	d := &device.Device{
		Name:            "PROT",
		Conn:            device.ConnConfig{Host: "h", Port: 502},
		Poll:            device.PollConfig{Interval: time.Second},
		Publish:         device.PublishConfig{Unit: 1, Mode: device.Mirror, Diag: 41000},
		BitsOffset:      &bits,
		RegistersOffset: &regs,
		Variables: []device.Variable{
			{Name: "EstadoDisyuntor", FC: 1, Addr: 10, Type: device.Bool, Order: device.ABCD, Scale: 1},
			{Name: "Frecuencia", FC: 3, Addr: 40048, Type: device.Float32, Order: device.ABCD, Scale: 1},
		},
	}
	s := New([]*device.Device{d})
	s.Update("PROT", map[string]float64{"EstadoDisyuntor": 1, "Frecuencia": 50}, []uint16{0b11}, 1, 1, StatusOK)

	coilBits, ok := s.ReadCoils(1, 9, 1) // 10 + (-1), offset de bits
	if !ok || !coilBits[0] {
		t.Fatalf("el coil tiene que caer en 9 (offset de bits -1): ok=%v bits=%v", ok, coilBits)
	}
	holdingRegs, ok := s.ReadHolding(1, 48, 2) // 40048 + (-40000), offset de registros
	if !ok || decodeF32(holdingRegs) != 50 {
		t.Fatalf("el holding register tiene que caer en 48 (offset de registros -40000): ok=%v regs=%v", ok, holdingRegs)
	}
	// El offset de registros no se le tiene que haber aplicado al coil (10 +
	// -40000 seria negativo, ni siquiera representable como direccion valida).
	if _, ok := s.ReadCoils(1, 10, 1); ok {
		t.Fatal("el coil no se tiene que publicar en su direccion cruda sin offset (10): el offset de bits (-1) tiene que haberse aplicado")
	}
}

// Si el poller manda una mascara de un largo distinto al que le corresponde
// al equipo, no hay forma de saber a que variables corresponden los bits que
// faltan (o sobran): es un bug del poller, no una condicion de campo. El
// datastore no puede seguir publicando como si nada -- eso dejaria una
// palabra de mascara nueva conviviendo con una vieja, exactamente lo que el
// diseno prohibe. Tiene que marcar el equipo entero como no confiable este
// ciclo en vez de degradarse en silencio.
func TestShortMaskMarksDeviceUnreachable(t *testing.T) {
	d := manyVarsDevice()
	s := New([]*device.Device{d})

	// Ciclo bueno: 20 variables, todas OK (bits 0-19 en dos palabras), V0 en 12.5.
	s.Update("GRID", map[string]float64{"V0": 12.5}, []uint16{0xFFFF, 0x000F}, 1, 100, StatusOK)

	// Ciclo con la mascara corta: un equipo de 20 variables necesita 2
	// palabras de mascara, esta trae solo 1.
	s.Update("GRID", map[string]float64{"V0": 999}, []uint16{0xFFFF}, 2, 200, StatusOK)

	snap := s.Snapshot("GRID")
	if snap.Status != StatusUnreachable {
		t.Fatalf("con mascara corta el estado tiene que quedar Unreachable, hubo %v", snap.Status)
	}
	if snap.Failed != len(d.Variables) {
		t.Fatalf("con mascara corta se tienen que contar todas las variables como falladas, hubo %d de %d",
			snap.Failed, len(d.Variables))
	}
	for i, word := range snap.Mask {
		if word != 0 {
			t.Fatalf("con mascara corta todas las palabras de mascara tienen que quedar en cero, "+
				"palabra %d valia 0x%X", i, word)
		}
	}
	// El bloque de diagnostico tiene que reflejar lo mismo: fallas=20 (addr
	// Diag+4=44), estado=Unreachable (addr Diag+5=45).
	regs, ok := s.ReadHolding(1, 44, 2)
	if !ok {
		t.Fatal("no se pudo leer el bloque de diagnostico")
	}
	if regs[0] != uint16(len(d.Variables)) {
		t.Fatalf("la cantidad de fallas en el diagnostico tiene que ser %d, hubo %d", len(d.Variables), regs[0])
	}
	if Status(regs[1]) != StatusUnreachable {
		t.Fatalf("el estado en el diagnostico tiene que ser Unreachable, hubo %d", regs[1])
	}
	// El valor retenido del ciclo bueno anterior no se pisa con el 999 del
	// ciclo con mascara invalida: ningun fallo puede publicar datos viejos
	// (ni parciales) como si fueran frescos.
	regs, _ = s.ReadHolding(1, 0, 2) // V0 es la primera variable: addr 0
	if got := decodeF32(regs); got != 12.5 {
		t.Fatalf("el valor retenido no se tiene que tocar en un ciclo con mascara invalida, hubo %v", got)
	}
}

// Un equipo de mas de 16 variables con la mascara del largo correcto sigue
// funcionando normal: el chequeo de largo no tiene que interferir con el
// caso sano.
func TestCorrectLengthMaskStillWorks(t *testing.T) {
	d := manyVarsDevice()
	s := New([]*device.Device{d})
	s.Update("GRID", map[string]float64{"V19": 42}, []uint16{0xFFFF, 0x000F}, 5, 500, StatusOK)

	snap := s.Snapshot("GRID")
	if snap.Status != StatusOK {
		t.Fatalf("con la mascara del largo correcto el estado tiene que ser el que se publico, hubo %v", snap.Status)
	}
	if snap.Failed != 0 {
		t.Fatalf("con las 20 variables marcadas OK no tiene que haber fallas, hubo %d", snap.Failed)
	}
	if len(snap.Mask) != 2 || snap.Mask[0] != 0xFFFF || snap.Mask[1] != 0x000F {
		t.Fatalf("la mascara se tiene que publicar tal cual la mando el poller, hubo %v", snap.Mask)
	}
}

// Un equipo recien creado, antes de cualquier Update, tiene que publicar
// Unreachable -- no el cero-valor de Status, que numericamente coincide con
// StatusOK y le mentiria a un chequeo externo sobre un equipo que todavia no
// completo ningun ciclo (o que jamas lo va a completar, si esta mal
// configurado). Cubre tanto lo que devuelve el datastore (Snapshot) como el
// bloque de diagnostico que se publica por Modbus, que es el canal que
// consume el SCADA.
func TestNewDeviceStartsUnreachable(t *testing.T) {
	d := ambientDevice()
	s := New([]*device.Device{d})

	snap := s.Snapshot("AMB")
	if snap.Status != StatusUnreachable {
		t.Fatalf("un equipo recien creado tiene que arrancar Unreachable, hubo %v", snap.Status)
	}

	// Bloque de diagnostico de ambientDevice: Diag=10, estado en Diag+5=15.
	regs, ok := s.ReadHolding(1, 15, 1)
	if !ok {
		t.Fatal("no se pudo leer el bloque de diagnostico")
	}
	if Status(regs[0]) != StatusUnreachable {
		t.Fatalf("el estado en el bloque de diagnostico tiene que ser Unreachable, hubo %d", regs[0])
	}
}

// El fix del arranque en Unreachable no puede dejar al equipo pegado ahi: un
// ciclo bueno tiene que sacarlo de ese estado igual que antes.
func TestDeviceLeavesUnreachableAfterGoodCycle(t *testing.T) {
	d := ambientDevice()
	s := New([]*device.Device{d})
	s.Update("AMB", map[string]float64{"TempExterior": 25.5}, []uint16{0x1F}, 1, 1755000000, StatusOK)

	snap := s.Snapshot("AMB")
	if snap.Status != StatusOK {
		t.Fatalf("tras un ciclo OK el estado tiene que quedar OK, hubo %v", snap.Status)
	}

	regs, ok := s.ReadHolding(1, 15, 1)
	if !ok {
		t.Fatal("no se pudo leer el bloque de diagnostico")
	}
	if Status(regs[0]) != StatusOK {
		t.Fatalf("el bloque de diagnostico tiene que reflejar el estado OK, hubo %d", regs[0])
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
