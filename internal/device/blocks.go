package device

import "sort"

// maxGap es el hueco maximo que se tolera dentro de un bloque. Leer algunos
// registros de mas sale mas barato que una transaccion extra; un hueco grande no.
const maxGap = 8

// Block es una lectura en bloque: una sola transaccion Modbus que trae varias
// variables contiguas. Minimizar la carga Modbus es politica explicita en
// instalaciones industriales, no una optimizacion prematura.
type Block struct {
	Unit  byte
	FC    byte
	Addr  uint16 // direccion de protocolo, con el offset ya aplicado
	Count uint16
	Vars  []int // indices en el slice original de variables
}

type keyed struct {
	idx  int
	unit byte
	fc   byte
	addr int
	regs int
}

// GroupBlocks agrupa las variables de d en la menor cantidad de lecturas
// posible. Corta al cambiar de esclavo o de funcion, ante un hueco mayor a
// maxGap, o al pasarse de maxRegs registros.
//
// Recibe el equipo entero (no solo el slice de variables) porque cada
// variable puede necesitar un desplazamiento de protocolo distinto segun su
// espacio de direcciones -- ver Device.OffsetFor.
//
// v.Unit se usa tal cual, SIN resolver el 0 (esclavo omitido en el YAML) al
// unit del equipo: esa resolucion tiene que haber pasado ya, una sola vez, al
// cargar la configuracion (internal/config.LoadDevice). Si se hiciera aca en
// cambio de aca, seria demasiado tarde: dos variables del mismo esclavo real,
// una con el campo explicito y otra omitido, agruparian bajo claves distintas
// (el valor explicito contra 0) y terminarian en dos bloques -- dos
// transacciones Modbus contra el mismo esclavo en vez de una.
func GroupBlocks(d *Device, maxRegs uint16) []Block {
	if len(d.Variables) == 0 {
		return nil
	}
	items := make([]keyed, 0, len(d.Variables))
	for i, v := range d.Variables {
		items = append(items, keyed{
			idx: i, unit: v.Unit, fc: v.FC,
			addr: int(v.Addr) + d.OffsetFor(v),
			regs: v.Type.Registers(),
		})
	}
	sort.Slice(items, func(a, b int) bool {
		if items[a].unit != items[b].unit {
			return items[a].unit < items[b].unit
		}
		if items[a].fc != items[b].fc {
			return items[a].fc < items[b].fc
		}
		return items[a].addr < items[b].addr
	})

	var blocks []Block
	var cur *Block
	var curEnd int

	flush := func() {
		if cur != nil {
			blocks = append(blocks, *cur)
			cur = nil
		}
	}
	for _, it := range items {
		end := it.addr + it.regs
		if cur != nil &&
			cur.Unit == it.unit && cur.FC == it.fc &&
			it.addr-curEnd <= maxGap &&
			end-int(cur.Addr) <= int(maxRegs) {
			cur.Vars = append(cur.Vars, it.idx)
			if end > curEnd {
				curEnd = end
				cur.Count = uint16(end - int(cur.Addr))
			}
			continue
		}
		flush()
		cur = &Block{Unit: it.unit, FC: it.fc, Addr: uint16(it.addr), Count: uint16(it.regs), Vars: []int{it.idx}}
		curEnd = end
	}
	flush()
	return blocks
}
