package device

import "testing"

func TestGroupBlocksContiguous(t *testing.T) {
	// Tres floats pegados en el mismo esclavo: una sola lectura de 6 registros.
	vars := []Variable{
		{Name: "a", Unit: 34, FC: 3, Addr: 2, Type: Float32},
		{Name: "b", Unit: 34, FC: 3, Addr: 4, Type: Float32},
		{Name: "c", Unit: 34, FC: 3, Addr: 6, Type: Float32},
	}
	blocks := GroupBlocks(vars, 0, 125)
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
	if got := len(GroupBlocks(vars, 0, 125)); got != 2 {
		t.Fatalf("distinto esclavo tiene que dar bloques distintos, hubo %d", got)
	}
}

func TestGroupBlocksSplitsByFunction(t *testing.T) {
	vars := []Variable{
		{Name: "a", Unit: 1, FC: 3, Addr: 0, Type: Uint16},
		{Name: "b", Unit: 1, FC: 1, Addr: 0, Type: Bool},
	}
	if got := len(GroupBlocks(vars, 0, 125)); got != 2 {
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
	if got := len(GroupBlocks(vars, 0, 125)); got != 2 {
		t.Fatalf("un hueco de 516 registros tiene que cortar el bloque, hubo %d", got)
	}
}

func TestGroupBlocksRespectsMax(t *testing.T) {
	// 100 floats seguidos = 200 registros: no entran en una lectura de 125.
	var vars []Variable
	for i := 0; i < 100; i++ {
		vars = append(vars, Variable{Name: "v", Unit: 1, FC: 3, Addr: uint16(i * 2), Type: Float32})
	}
	blocks := GroupBlocks(vars, 0, 125)
	if len(blocks) < 2 {
		t.Fatalf("se esperaba mas de un bloque, hubo %d", len(blocks))
	}
	for _, b := range blocks {
		if b.Count > 125 {
			t.Fatalf("bloque de %d registros, excede el maximo", b.Count)
		}
	}
}

func TestGroupBlocksAppliesOffset(t *testing.T) {
	// Convencion de fabricante: direcciones 40000+, offset -40000.
	vars := []Variable{{Name: "f", Unit: 1, FC: 3, Addr: 40048, Type: Float32}}
	blocks := GroupBlocks(vars, -40000, 125)
	if blocks[0].Addr != 48 {
		t.Fatalf("el offset no se aplico: addr=%d", blocks[0].Addr)
	}
}
