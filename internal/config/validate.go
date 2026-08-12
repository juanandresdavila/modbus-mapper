package config

import (
	"fmt"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

// diagRegs es el tamano del bloque de diagnostico para n variables:
// epoch(2) + mascara(1) + ciclo(1) + fallas(1) + estado(1) + mascara extra.
func diagRegs(n int) uint16 {
	extra := 0
	if n > 16 {
		extra = (n - 1) / 16 // registros de mascara mas alla del primero
	}
	return uint16(6 + extra)
}

// PublishedRange devuelve el rango de holding registers que ocupa el equipo,
// incluido su bloque de diagnostico. No incluye coils: viven en un espacio
// de direcciones completamente distinto -- ver PublishedCoilRange.
func PublishedRange(d *device.Device) (lo, hi uint16) {
	lo, hi = d.Publish.Diag, d.Publish.Diag+diagRegs(len(d.Variables))
	first := true
	for _, v := range d.Variables {
		if v.Type == device.Bool {
			continue // los bool viven en el espacio de coils, no de holding
		}
		var a uint16
		if d.Publish.Mode == device.Mirror {
			a = uint16(int(v.Addr) + d.OffsetFor(v))
		} else {
			a = d.Publish.Base + publishOffset(d, v.Name)
		}
		b := a + uint16(v.Type.Registers())
		if first {
			lo, hi = min16(lo, a), max16(hi, b)
			first = false
			continue
		}
		lo, hi = min16(lo, a), max16(hi, b)
	}
	return lo, hi
}

// PublishedCoilRange devuelve el rango de coils que ocupa el equipo en el
// espacio de bits. A diferencia de PublishedRange, aca no hay bloque de
// diagnostico (vive en holding registers): el rango es puramente el de las
// variables bool. Un equipo sin ningun coil devuelve el rango vacio [0,0),
// que por construccion nunca se superpone con ningun otro rango (vacio o
// no) -- asi ValidateSet no necesita un caso especial para "sin coils".
func PublishedCoilRange(d *device.Device) (lo, hi uint16) {
	first := true
	for _, v := range d.Variables {
		if v.Type != device.Bool {
			continue
		}
		a := coilAddr(d, v)
		b := a + 1 // un coil es un bit: nunca ocupa mas de una direccion
		if first {
			lo, hi = a, b
			first = false
			continue
		}
		lo, hi = min16(lo, a), max16(hi, b)
	}
	return lo, hi
}

// coilAddr replica la direccion que Store.New() le asigna a un coil (ver
// internal/store/store.go): en modo espejo, la direccion cruda del
// fabricante mas el offset de protocolo que le corresponda (bits, coils y
// entradas discretas comparten un unico mapa de coils en tiempo de
// ejecucion -- ver Store.ReadCoils y el servidor Modbus, que atiende FC01 y
// FC02 desde la misma fuente); en modo compacto, la direccion cruda tal
// cual, sin reempacar contigua como los holding registers.
func coilAddr(d *device.Device, v device.Variable) uint16 {
	if d.Publish.Mode == device.Mirror {
		return uint16(int(v.Addr) + d.OffsetFor(v))
	}
	return v.Addr
}

// publishOffset da el desplazamiento de una variable en modo compacto: las
// variables se publican contiguas, en el orden de la lista, todas como Float32.
func publishOffset(d *device.Device, name string) uint16 {
	var off uint16
	for _, v := range d.Variables {
		if v.Name == name {
			return off
		}
		if v.Type != device.Bool {
			off += 2 // todo se publica como Float32
		}
	}
	return off
}

// ValidateDevice valida un equipo individual: funciones de escritura,
// tipos/ordenes desconocidos, testigos invalidos, desborde de direccion tras
// el offset de protocolo, y solapamiento del bloque de diagnostico con las
// variables publicadas.
func ValidateDevice(d *device.Device) error {
	if d.Name == "" {
		return fmt.Errorf("el equipo no tiene nombre")
	}
	if d.Conn.Host == "" || d.Conn.Port == 0 {
		return fmt.Errorf("%s: falta host o puerto", d.Name)
	}
	if d.Poll.Interval <= 0 {
		return fmt.Errorf("%s: el intervalo de poleo tiene que ser mayor a cero", d.Name)
	}
	if d.Publish.Mode != device.Compact && d.Publish.Mode != device.Mirror {
		return fmt.Errorf("%s: modo de publicacion desconocido %q", d.Name, d.Publish.Mode)
	}
	if len(d.Variables) == 0 {
		return fmt.Errorf("%s: no declara ninguna variable", d.Name)
	}
	seen := map[string]bool{}
	for _, v := range d.Variables {
		if v.Name == "" {
			return fmt.Errorf("%s: hay una variable sin nombre", d.Name)
		}
		if seen[v.Name] {
			return fmt.Errorf("%s: la variable %q esta repetida", d.Name, v.Name)
		}
		seen[v.Name] = true

		switch v.FC {
		case 1, 2, 3, 4:
		case 5, 6, 15, 16:
			return fmt.Errorf("%s/%s: la funcion %d es de escritura y este programa "+
				"no escribe nunca (los coils de comando abren interruptores)", d.Name, v.Name, v.FC)
		default:
			return fmt.Errorf("%s/%s: funcion Modbus desconocida: %d", d.Name, v.Name, v.FC)
		}
		if v.Type.Registers() == 0 {
			return fmt.Errorf("%s/%s: tipo de dato desconocido: %q", d.Name, v.Name, v.Type)
		}
		switch v.Type {
		case device.Int16, device.Uint16, device.Int32, device.Uint32, device.Float32, device.Bool:
		default:
			return fmt.Errorf("%s/%s: tipo de dato desconocido: %q", d.Name, v.Name, v.Type)
		}
		switch v.Order {
		case device.ABCD, device.CDAB, device.DCBA:
		default:
			return fmt.Errorf("%s/%s: orden de bytes desconocido: %q", d.Name, v.Name, v.Order)
		}

		// La direccion real que se lee (o se publica en modo espejo) es
		// Addr + offset de protocolo, calculada con aritmetica de enteros
		// con signo. Si el resultado cae fuera de [0, 65535] antes de la
		// conversion a uint16, esa conversion envuelve en silencio y el
		// gateway termina apuntando a un registro arbitrario del equipo sin
		// ninguna senal de que algo esta mal.
		//
		// El offset que corresponde depende del espacio de direcciones de
		// v.FC (ver Device.OffsetFor): puede venir del general o de uno de
		// los dos especificos por espacio.
		off := d.OffsetFor(v)
		addr := int(v.Addr) + off
		if addr < 0 || addr > 0xFFFF {
			return fmt.Errorf("%s/%s: la direccion %d mas el offset de protocolo %d da %d, "+
				"fuera del rango valido de Modbus [0-65535]",
				d.Name, v.Name, v.Addr, off, addr)
		}
		last := addr + v.Type.Registers() - 1
		if last > 0xFFFF {
			return fmt.Errorf("%s/%s: la direccion %d mas el offset de protocolo %d ocupa hasta "+
				"el registro %d (tipo %s, %d registros), fuera del rango valido de Modbus [0-65535]",
				d.Name, v.Name, v.Addr, off, last, v.Type, v.Type.Registers())
		}

		if v.Witness != nil && v.Witness.Min >= v.Witness.Max {
			return fmt.Errorf("%s/%s: rango del testigo invalido (%v-%v)",
				d.Name, v.Name, v.Witness.Min, v.Witness.Max)
		}
	}
	// El bloque de diagnostico no puede pisar variables publicadas.
	diagLo := d.Publish.Diag
	diagHi := diagLo + diagRegs(len(d.Variables))
	for _, v := range d.Variables {
		if v.Type == device.Bool {
			continue
		}
		var a uint16
		if d.Publish.Mode == device.Mirror {
			a = uint16(int(v.Addr) + d.OffsetFor(v))
		} else {
			a = d.Publish.Base + publishOffset(d, v.Name)
		}
		b := a + uint16(v.Type.Registers())
		if a < diagHi && diagLo < b {
			return fmt.Errorf("%s: el bloque de diagnostico (%d-%d) pisa a la variable %s (%d-%d)",
				d.Name, diagLo, diagHi-1, v.Name, a, b-1)
		}
	}
	return nil
}

// ValidateSet valida el conjunto: nombres unicos y sin choques de direcciones
// entre equipos que comparten unit ID, en los dos espacios independientes
// (holding/input registers y coils/entradas discretas). Los dos se chequean
// por separado -- PublishedRange y PublishedCoilRange -- porque son
// independientes en el protocolo: un par de equipos puede tener los
// registros bien separados y los coils encimados, o al reves, y un unico
// rango combinado daria falsos positivos en el primer caso y falsos
// negativos en el segundo.
func ValidateSet(devs []*device.Device) error {
	names := map[string]bool{}
	for _, d := range devs {
		if names[d.Name] {
			return fmt.Errorf("hay dos equipos con el nombre %q", d.Name)
		}
		names[d.Name] = true
	}
	for i := 0; i < len(devs); i++ {
		for j := i + 1; j < len(devs); j++ {
			a, b := devs[i], devs[j]
			if a.Publish.Unit != b.Publish.Unit {
				continue
			}
			aLo, aHi := PublishedRange(a)
			bLo, bHi := PublishedRange(b)
			if aLo < bHi && bLo < aHi {
				return fmt.Errorf("%s (%d-%d) y %s (%d-%d) se pisan en el unit %d: "+
					"cambia la base de alguno de los dos",
					a.Name, aLo, aHi-1, b.Name, bLo, bHi-1, a.Publish.Unit)
			}
			aCoilLo, aCoilHi := PublishedCoilRange(a)
			bCoilLo, bCoilHi := PublishedCoilRange(b)
			if aCoilLo < bCoilHi && bCoilLo < aCoilHi {
				return fmt.Errorf("%s (%d-%d) y %s (%d-%d) se pisan en los coils del unit %d: "+
					"cambia la direccion de los coils de alguno de los dos",
					a.Name, aCoilLo, aCoilHi-1, b.Name, bCoilLo, bCoilHi-1, a.Publish.Unit)
			}
		}
	}
	return nil
}

func min16(a, b uint16) uint16 {
	if a < b {
		return a
	}
	return b
}
func max16(a, b uint16) uint16 {
	if a > b {
		return a
	}
	return b
}
