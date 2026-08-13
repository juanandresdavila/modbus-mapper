package device

import "testing"

// devWithOffset arma un equipo minimo solo para ejercitar GroupBlocks con un
// unico desplazamiento general, que es el caso comun de estos tests.
func devWithOffset(vars []Variable, offset int) *Device {
	return &Device{Variables: vars, ProtocolOffset: offset}
}

func TestGroupBlocksContiguous(t *testing.T) {
	// Tres floats pegados en el mismo esclavo: una sola lectura de 6 registros.
	vars := []Variable{
		{Name: "a", Unit: 34, FC: 3, Addr: 2, Type: Float32},
		{Name: "b", Unit: 34, FC: 3, Addr: 4, Type: Float32},
		{Name: "c", Unit: 34, FC: 3, Addr: 6, Type: Float32},
	}
	blocks := GroupBlocks(devWithOffset(vars, 0), 125)
	if len(blocks) != 1 {
		t.Fatalf("se esperaba 1 bloque, hubo %d", len(blocks))
	}
	if blocks[0].Addr != 2 || blocks[0].Count != 6 {
		t.Fatalf("bloque incorrecto: addr=%d count=%d", blocks[0].Addr, blocks[0].Count)
	}
	if len(blocks[0].Vars) != 3 {
		t.Fatalf("se esperaban 3 variables en el bloque, hubo %d", len(blocks[0].Vars))
	}
}

func TestGroupBlocksSplitsBySlave(t *testing.T) {
	vars := []Variable{
		{Name: "a", Unit: 29, FC: 3, Addr: 0, Type: Int16},
		{Name: "b", Unit: 30, FC: 3, Addr: 0, Type: Int16},
	}
	if got := len(GroupBlocks(devWithOffset(vars, 0), 125)); got != 2 {
		t.Fatalf("distinto esclavo tiene que dar bloques distintos, hubo %d", got)
	}
}

func TestGroupBlocksSplitsByFunction(t *testing.T) {
	vars := []Variable{
		{Name: "a", Unit: 1, FC: 3, Addr: 0, Type: Uint16},
		{Name: "b", Unit: 1, FC: 1, Addr: 0, Type: Bool},
	}
	if got := len(GroupBlocks(devWithOffset(vars, 0), 125)); got != 2 {
		t.Fatalf("distinta funcion tiene que dar bloques distintos, hubo %d", got)
	}
}

func TestGroupBlocksCutsOnGap(t *testing.T) {
	// Un hueco grande no se salva: leer 500 registros para aprovechar dos
	// variables seria peor que hacer dos lecturas.
	vars := []Variable{
		{Name: "a", Unit: 1, FC: 3, Addr: 0, Type: Uint16},
		{Name: "b", Unit: 1, FC: 3, Addr: 516, Type: Float32},
	}
	if got := len(GroupBlocks(devWithOffset(vars, 0), 125)); got != 2 {
		t.Fatalf("un hueco de 516 registros tiene que cortar el bloque, hubo %d", got)
	}
}

func TestGroupBlocksRespectsMax(t *testing.T) {
	// 100 floats seguidos = 200 registros: no entran en una lectura de 125.
	var vars []Variable
	for i := 0; i < 100; i++ {
		vars = append(vars, Variable{Name: "v", Unit: 1, FC: 3, Addr: uint16(i * 2), Type: Float32})
	}
	blocks := GroupBlocks(devWithOffset(vars, 0), 125)
	if len(blocks) < 2 {
		t.Fatalf("se esperaba mas de un bloque, hubo %d", len(blocks))
	}
	for _, b := range blocks {
		if b.Count > 125 {
			t.Fatalf("bloque de %d registros, excede el maximo", b.Count)
		}
	}
}

// Minor de la revision (grupo C): TestGroupBlocksRespectsMax de arriba
// verifica el tope de un bloque, pero no que TODAS las variables terminen
// cubiertas por ALGUN bloque. No hay bug hoy (esta verificado), pero faltaba
// el candado: una variable que se cayera de todos los bloques (por ejemplo,
// un futuro cambio que rompa el corte al pasarse de maxRegs) nunca se
// leeria, en silencio -- ni siquiera aparece como excepcion Modbus, el
// gateway simplemente nunca la pide.
func TestGroupBlocksCoversEveryVariable(t *testing.T) {
	var vars []Variable
	for i := 0; i < 100; i++ {
		vars = append(vars, Variable{Name: "v", Unit: 1, FC: 3, Addr: uint16(i * 2), Type: Float32})
	}
	blocks := GroupBlocks(devWithOffset(vars, 0), 125)

	seen := make([]int, len(vars))
	for _, b := range blocks {
		for _, idx := range b.Vars {
			seen[idx]++
		}
	}
	for i, n := range seen {
		if n != 1 {
			t.Fatalf("variable %d cubierta %d veces (se esperaba exactamente 1): en 0 esa variable "+
				"nunca se leeria; en mas de 1, alguna lectura Modbus seria redundante", i, n)
		}
	}
}

func TestGroupBlocksAppliesOffset(t *testing.T) {
	// Convencion de fabricante: direcciones 40000+, offset -40000. Con un
	// solo offset general declarado, tiene que aplicarse igual que siempre
	// (compatibilidad con todo YAML que solo usa offset_protocolo).
	vars := []Variable{{Name: "f", Unit: 1, FC: 3, Addr: 40048, Type: Float32}}
	blocks := GroupBlocks(devWithOffset(vars, -40000), 125)
	if blocks[0].Addr != 48 {
		t.Fatalf("el offset no se aplico: addr=%d", blocks[0].Addr)
	}
}

// Un equipo real puede numerar coils y holding registers en tablas de
// fabricante separadas, con desplazamientos distintos (la convencion
// Modicon clasica). GroupBlocks tiene que aplicar el que corresponda a cada
// variable, no uno solo para todas.
func TestGroupBlocksAppliesDifferentOffsetPerSpace(t *testing.T) {
	bits := -1
	regs := -40000
	d := &Device{
		BitsOffset:      &bits,
		RegistersOffset: &regs,
		Variables: []Variable{
			{Name: "coil", Unit: 1, FC: 1, Addr: 10, Type: Bool},
			{Name: "reg", Unit: 1, FC: 3, Addr: 40048, Type: Float32},
		},
	}
	blocks := GroupBlocks(d, 125)
	if len(blocks) != 2 {
		t.Fatalf("se esperaban 2 bloques (funciones distintas), hubo %d", len(blocks))
	}
	// fc=1 ordena antes que fc=3: el bloque de coils es el primero.
	if blocks[0].FC != 1 || blocks[0].Addr != 9 {
		t.Fatalf("el coil tenia que quedar en addr 9 (10-1, offset de bits): fc=%d addr=%d",
			blocks[0].FC, blocks[0].Addr)
	}
	if blocks[1].FC != 3 || blocks[1].Addr != 48 {
		t.Fatalf("el holding register tenia que quedar en addr 48 (40048-40000, offset de registros): fc=%d addr=%d",
			blocks[1].FC, blocks[1].Addr)
	}
}
