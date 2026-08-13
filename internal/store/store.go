// Package store mantiene el mapa unificado en memoria que consumen el servidor
// Modbus, el HTTP y la historia.
package store

import (
	"log"
	"sync"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

type Status uint16

const (
	StatusOK          Status = 0
	StatusPartial     Status = 1
	StatusTotal       Status = 2
	StatusUnreachable Status = 3
)

// Snapshot es una foto consistente del estado de un equipo.
type Snapshot struct {
	Device string
	Values map[string]float64
	Mask   []uint16
	Cycle  uint16
	// Epoch es el latido: se actualiza TODOS los ciclos, terminen o no en
	// una lectura buena. Es lo que se publica en el bloque de diagnostico
	// Modbus -- un contrato con el SCADA, no se le cambia el significado.
	Epoch  int64
	Status Status
	Failed int
	// LastGoodEpoch es el epoch del ultimo ciclo con al menos una lectura
	// buena; cero si todavia no hubo ninguna. A diferencia de Epoch, esto SI
	// se congela cuando el equipo deja de responder -- es lo que permite
	// medir la antiguedad real del dato en /api/salud (ver internal/web).
	LastGoodEpoch int64
}

type devState struct {
	dev *device.Device
	// holdingAddr da, por nombre de variable, la direccion publicada.
	holdingAddr map[string]uint16
	coilAddr    map[string]uint16
	values      map[string]float64
	mask        []uint16
	cycle       uint16
	epoch       int64
	status      Status
	failed      int
	// lastGoodEpoch es el epoch del ULTIMO ciclo que trajo al menos una
	// lectura buena (algun bit de mask en uno, en Update -- no que values
	// venga no vacio: poll() puede llenar values parcialmente en un ciclo
	// que igual termina con la mascara efectiva en cero, ver el comentario
	// en Update) -- a proposito distinto de epoch, que se actualiza TODOS
	// los ciclos y es el latido del gateway (el contrato del bloque de
	// diagnostico Modbus, que no se toca). Cero significa "nunca hubo
	// ninguna lectura buena". Ver Snapshot.LastGoodEpoch.
	lastGoodEpoch int64
}

// Store es el mapa unificado en memoria. Los pollers escriben con Update, y
// el servidor Modbus, el panel HTTP y la historia leen con Snapshot,
// ReadHolding y ReadCoils. Pensado para muchos lectores concurrentes y un
// solo escritor por equipo (el poller de ese equipo).
type Store struct {
	mu   sync.RWMutex
	devs map[string]*devState
	// holding[unit][addr] y coils[unit][addr]: mapas dispersos, porque en modo
	// espejo las direcciones pueden ser ralas (un equipo puede publicar recien
	// desde 40000+).
	holding map[byte]map[uint16]uint16
	coils   map[byte]map[uint16]bool
}

// New arma el datastore y reserva de antemano todas las direcciones que cada
// equipo va a publicar (variables + bloque de diagnostico), asi ReadHolding y
// ReadCoils pueden distinguir "direccion no mapeada" de "direccion mapeada
// pero sin dato todavia".
func New(devs []*device.Device) *Store {
	s := &Store{
		devs:    map[string]*devState{},
		holding: map[byte]map[uint16]uint16{},
		coils:   map[byte]map[uint16]bool{},
	}
	for _, d := range devs {
		st := &devState{
			dev:         d,
			holdingAddr: map[string]uint16{},
			coilAddr:    map[string]uint16{},
			values:      map[string]float64{},
			mask:        make([]uint16, maskRegs(len(d.Variables))),
			// Un equipo recien creado todavia no completo ningun ciclo de
			// poleo (y puede no completarlo nunca, si esta mal configurado).
			// El cero-valor de Status coincide numericamente con StatusOK,
			// asi que sin esto el bloque de diagnostico Modbus -- el canal
			// que consume el SCADA -- publicaria "todo bien" para un equipo
			// que jamas respondio. Arranca en StatusUnreachable, que es la
			// verdad hasta el primer Update. failed acompaña al mismo estado
			// por la misma razon: contarlo en cero mentiria igual que Status
			// en su cero-valor -- un equipo que nunca respondio no tiene
			// "cero variables en falla", tiene TODAS en falla.
			status: StatusUnreachable,
			failed: len(d.Variables),
		}
		var off uint16
		for _, v := range d.Variables {
			if v.Type == device.Bool {
				a := v.Addr
				if d.Publish.Mode == device.Mirror {
					a = uint16(int(v.Addr) + d.OffsetFor(v))
				}
				st.coilAddr[v.Name] = a
				s.ensureCoils(d.Publish.Unit)[a] = false
				continue
			}
			var a uint16
			if d.Publish.Mode == device.Mirror {
				a = uint16(int(v.Addr) + d.OffsetFor(v))
			} else {
				a = d.Publish.Base + off
				off += 2 // todo se publica como Float32
			}
			st.holdingAddr[v.Name] = a
			h := s.ensureHolding(d.Publish.Unit)
			h[a], h[a+1] = 0, 0
		}
		// Reservar y escribir el bloque de diagnostico inicial. Se delega en
		// writeDiag (el mismo camino que usa Update) en vez de zonificar los
		// registros a mano, para que este tercer punto de escritura del
		// bloque de diagnostico no pueda divergir del layout real: ver el
		// comentario de writeDiag.
		s.writeDiag(st)
		s.devs[d.Name] = st
	}
	return s
}

// maskRegs es la cantidad de registros de 16 bits que hacen falta para la
// mascara de validez de n variables (un bit por variable).
func maskRegs(n int) int {
	if n <= 0 {
		return 1
	}
	return (n + 15) / 16
}

// hasAnyBit dice si alguna palabra de la mascara tiene algun bit en uno --
// "hubo al menos una lectura buena este ciclo", la version correcta de esa
// pregunta (ver el comentario en Update). No distingue CUAL variable, alcanza
// con saber que hubo alguna.
func hasAnyBit(mask []uint16) bool {
	for _, w := range mask {
		if w != 0 {
			return true
		}
	}
	return false
}

func (s *Store) ensureHolding(unit byte) map[uint16]uint16 {
	if s.holding[unit] == nil {
		s.holding[unit] = map[uint16]uint16{}
	}
	return s.holding[unit]
}

func (s *Store) ensureCoils(unit byte) map[uint16]bool {
	if s.coils[unit] == nil {
		s.coils[unit] = map[uint16]bool{}
	}
	return s.coils[unit]
}

// Update publica un ciclo completo de un equipo. Las variables ausentes en
// values conservan su ultimo valor bueno: nunca se publica 0 ni NaN ante falla,
// la validez se senala en la mascara.
func (s *Store) Update(devName string, values map[string]float64, mask []uint16,
	cycle uint16, epoch int64, st Status) {

	s.mu.Lock()
	defer s.mu.Unlock()
	ds := s.devs[devName]
	if ds == nil {
		return
	}

	// Una mascara de largo distinto al que le corresponde al equipo es un bug
	// del poller (no una condicion de campo): no hay forma de saber a que
	// variables corresponden los bits que faltan o sobran. Escribirla tal
	// cual dejaria una palabra de mascara nueva conviviendo con una vieja, y
	// el estado/fallas calculados sobre esa mezcla mentirian. En vez de
	// degradarse en silencio, todo el ciclo se descarta y el equipo entero
	// se marca no confiable: mascara en cero, Unreachable, todas las
	// variables contadas como falladas. Los valores retenidos (el ultimo
	// dato bueno) no se tocan; la falla se senala en mascara/estado, no
	// pisando el dato.
	if len(mask) != len(ds.mask) {
		log.Printf("store: %s: ciclo %d descartado, la mascara trajo %d palabras y hacian falta %d "+
			"(desajuste del poller) -- equipo marcado Unreachable", devName, cycle, len(mask), len(ds.mask))
		for i := range ds.mask {
			ds.mask[i] = 0
		}
		ds.cycle, ds.epoch, ds.status = cycle, epoch, StatusUnreachable
		ds.failed = len(ds.dev.Variables)
		s.writeDiag(ds)
		return
	}

	h := s.ensureHolding(ds.dev.Publish.Unit)
	c := s.ensureCoils(ds.dev.Publish.Unit)

	for name, v := range values {
		ds.values[name] = v
		if a, ok := ds.holdingAddr[name]; ok {
			regs := device.EncodeFloat32(v)
			h[a], h[a+1] = regs[0], regs[1]
		}
		if a, ok := ds.coilAddr[name]; ok {
			c[a] = v != 0
		}
	}
	copy(ds.mask, mask)
	ds.cycle, ds.epoch, ds.status = cycle, epoch, st
	// lastGoodEpoch solo avanza si este ciclo trajo al menos una lectura
	// buena -- a diferencia de epoch, que se acaba de actualizar arriba SIN
	// esa condicion porque es el latido del gateway (el poller sigue vivo),
	// no la frescura del dato. Confundir los dos es el bug que /api/salud
	// tenia: con epoch solo, la edad publicada quedaba clavada cerca de cero
	// para un equipo caido mientras el gateway seguia poleando -- ver
	// Snapshot.LastGoodEpoch y el endpoint de salud en internal/web.
	//
	// El avance se basa en MASK (algun bit en uno), no en que values no este
	// vacio: poll() puede llenar parcialmente el mapa de valores con los
	// bloques que alcanzo a decodificar antes de que el enlace se cayera a
	// mitad de ciclo, y ese values no vacio conviviria con mask en cero
	// (Machine.Step ya fuerza la mascara efectiva a cero en un ciclo
	// inalcanzable -- ver internal/poller). Si lastGoodEpoch avanzara con
	// values solo, un equipo con un esclavo colgado que hace timeout todos
	// los ciclos (algunos bloques previos si responden) publicaria edad
	// cerca de cero con estado no alcanzable: el sintoma exacto que este
	// campo existe para evitar.
	if hasAnyBit(mask) {
		ds.lastGoodEpoch = epoch
	}

	ds.failed = 0
	for i := range ds.dev.Variables {
		if i/16 < len(ds.mask) && ds.mask[i/16]&(1<<(i%16)) == 0 {
			ds.failed++
		}
	}

	s.writeDiag(ds)
}

// writeDiag escribe el bloque de diagnostico de un equipo a partir de su
// estado ya actualizado en ds. Un solo lugar para el layout de registros
// (que es un contrato) evita que el camino normal y el de mascara invalida
// terminen escribiendolo de formas distintas.
//
// El orden de los primeros cuatro registros es el contrato heredado:
// epoch(+0,+1), mascara[0](+2), ciclo(+3). Los campos nuevos crecen hacia
// adelante para no mover nada de lo que ya este leyendo un cliente.
func (s *Store) writeDiag(ds *devState) {
	h := s.ensureHolding(ds.dev.Publish.Unit)
	d := ds.dev.Publish.Diag
	h[d] = uint16(ds.epoch >> 16)
	h[d+1] = uint16(ds.epoch & 0xFFFF)
	h[d+2] = ds.mask[0]
	h[d+3] = ds.cycle
	h[d+4] = uint16(ds.failed)
	h[d+5] = uint16(ds.status)
	for i := 1; i < len(ds.mask); i++ {
		h[d+5+uint16(i)] = ds.mask[i]
	}
}

// Snapshot devuelve una foto consistente del estado de un equipo. Si el
// nombre no existe, devuelve el cero-valor con Device seteado (sin panic).
func (s *Store) Snapshot(devName string) Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ds := s.devs[devName]
	if ds == nil {
		return Snapshot{Device: devName}
	}
	vals := make(map[string]float64, len(ds.values))
	for k, v := range ds.values {
		vals[k] = v
	}
	mask := append([]uint16(nil), ds.mask...)
	return Snapshot{
		Device: devName, Values: vals, Mask: mask, Cycle: ds.cycle,
		Epoch: ds.epoch, Status: ds.status, Failed: ds.failed,
		LastGoodEpoch: ds.lastGoodEpoch,
	}
}

// Devices lista los nombres de los equipos que conoce el datastore.
func (s *Store) Devices() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.devs))
	for n := range s.devs {
		out = append(out, n)
	}
	return out
}

// ReadHolding sirve al servidor Modbus. Devuelve false si alguna direccion del
// rango no esta mapeada, para que el servidor conteste excepcion 2 en vez de
// devolver ceros que el SCADA tomaria por datos.
func (s *Store) ReadHolding(unit byte, addr, count uint16) ([]uint16, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	h := s.holding[unit]
	// addr+count en aritmetica de uint16 puede desbordar (por ejemplo
	// addr=65530, count=10): el rango pedido se sale del espacio de
	// direcciones Modbus [0,65535], que no existe, pero la suma envuelta
	// puede caer de vuelta en direcciones bajas que SI estan mapeadas (de
	// otro equipo) y devolver datos ajenos como si fueran del rango pedido.
	// La comparacion en int, antes de que el bucle de abajo haga la suma en
	// uint16, es lo que lo evita.
	if h == nil || int(addr)+int(count) > 0x10000 {
		return nil, false
	}
	out := make([]uint16, count)
	for i := uint16(0); i < count; i++ {
		v, ok := h[addr+i]
		if !ok {
			return nil, false
		}
		out[i] = v
	}
	return out, true
}

// ReadCoils es el equivalente de ReadHolding para coils (FC01).
func (s *Store) ReadCoils(unit byte, addr, count uint16) ([]bool, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.coils[unit]
	// Mismo desborde que ReadHolding (ver ahi el comentario), en el espacio
	// de coils.
	if c == nil || int(addr)+int(count) > 0x10000 {
		return nil, false
	}
	out := make([]bool, count)
	for i := uint16(0); i < count; i++ {
		v, ok := c[addr+i]
		if !ok {
			return nil, false
		}
		out[i] = v
	}
	return out, true
}
