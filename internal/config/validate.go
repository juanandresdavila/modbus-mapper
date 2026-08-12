package config

import "github.com/juanandresdavila/modbus-mapper/internal/device"

// ValidateDevice valida un equipo individual. Sin implementar todavia:
// implementadas en la tarea siguiente.
func ValidateDevice(d *device.Device) error {
	return nil
}

// ValidateSet valida el conjunto de equipos cargados de un directorio
// (choques de direcciones entre equipos que comparten unit). Sin implementar
// todavia: implementadas en la tarea siguiente.
func ValidateSet(devs []*device.Device) error {
	return nil
}
