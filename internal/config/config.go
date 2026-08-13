// Package config carga y valida las definiciones de equipo en YAML.
package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/juanandresdavila/modbus-mapper/internal/device"
)

// Los tipos yaml* son la forma en disco. Se traducen al modelo de device para
// que el resto del programa no dependa del formato del archivo. Las claves
// del YAML quedan en castellano (es el idioma del proyecto); los campos Go
// que las reciben, en ingles.
type yamlFile struct {
	Equipment struct {
		Name        string `yaml:"nombre"`
		Description string `yaml:"descripcion"`
	} `yaml:"equipo"`
	Connection struct {
		Host              string        `yaml:"host"`
		Port              int           `yaml:"puerto"`
		Timeout           time.Duration `yaml:"timeout"`
		Retries           int           `yaml:"reintentos"`
		MaxConnsPerMinute int           `yaml:"conexiones_por_minuto_max"`
		Backoff           struct {
			Initial time.Duration `yaml:"inicial"`
			Max     time.Duration `yaml:"maximo"`
		} `yaml:"backoff"`
	} `yaml:"conexion"`
	Polling struct {
		Interval time.Duration `yaml:"intervalo"`
		Grace    time.Duration `yaml:"gracia"`
		Watchdog time.Duration `yaml:"watchdog"`
	} `yaml:"poleo"`
	Reading struct {
		ProtocolOffset int `yaml:"offset_protocolo"`
		// BitsOffset y RegistersOffset son *int (no int) a proposito: un
		// campo ausente en el YAML tiene que quedar en nil para caer al
		// general (ProtocolOffset), y un campo declarado en 0 -- un valor
		// legitimo, no "sin declarar" -- tiene que ganarle al general. Con
		// int no hay forma de distinguir esos dos casos.
		BitsOffset      *int `yaml:"offset_protocolo_bits"`
		RegistersOffset *int `yaml:"offset_protocolo_registros"`
	} `yaml:"lectura"`
	Publish struct {
		Unit byte   `yaml:"unit"`
		Mode string `yaml:"modo"`
		Base uint16 `yaml:"base"`
		Diag uint16 `yaml:"diagnostico"`
	} `yaml:"publicar"`
	Variables []yamlVar `yaml:"variables"`
}

type yamlVar struct {
	Name    string  `yaml:"nombre"`
	Unit    byte    `yaml:"unit"`
	FC      byte    `yaml:"fc"`
	Addr    uint16  `yaml:"addr"`
	Type    string  `yaml:"tipo"`
	Order   string  `yaml:"orden"`
	Scale   float64 `yaml:"escala"`
	Units   string  `yaml:"unidad"`
	Witness *struct {
		Min float64 `yaml:"min"`
		Max float64 `yaml:"max"`
	} `yaml:"testigo"`
}

// LoadDevice lee un YAML de equipo y lo valida.
func LoadDevice(path string) (*device.Device, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("leyendo %s: %w", path, err)
	}
	var f yamlFile
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true) // un campo mal escrito es un error, no un silencio
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("interpretando %s: %w", path, err)
	}

	d := &device.Device{
		Name:            f.Equipment.Name,
		Description:     f.Equipment.Description,
		ProtocolOffset:  f.Reading.ProtocolOffset,
		BitsOffset:      f.Reading.BitsOffset,
		RegistersOffset: f.Reading.RegistersOffset,
		Conn: device.ConnConfig{
			Host:              f.Connection.Host,
			Port:              f.Connection.Port,
			Timeout:           orDuration(f.Connection.Timeout, 2*time.Second),
			Retries:           f.Connection.Retries,
			MaxConnsPerMinute: f.Connection.MaxConnsPerMinute,
			BackoffInitial:    orDuration(f.Connection.Backoff.Initial, time.Second),
			BackoffMax:        orDuration(f.Connection.Backoff.Max, time.Minute),
		},
		Poll: device.PollConfig{
			Interval: orDuration(f.Polling.Interval, time.Second),
			Grace:    f.Polling.Grace,
			Watchdog: orDuration(f.Polling.Watchdog, time.Minute),
		},
		Publish: device.PublishConfig{
			Unit: f.Publish.Unit,
			Mode: device.PublishMode(orString(f.Publish.Mode, string(device.Compact))),
			Base: f.Publish.Base,
			Diag: f.Publish.Diag,
		},
	}
	for _, v := range f.Variables {
		// El esclavo de la variable, si el YAML lo omite (v.Unit == 0), es
		// el del equipo (d.Publish.Unit): se resuelve ACA, una sola vez al
		// cargar la configuracion, no cada vez que algo necesita el unit de
		// una variable. Antes se dejaba el 0 crudo hasta el momento de leer
		// (internal/poller), pero device.GroupBlocks agrupa bloques ANTES de
		// eso -- agrupaba con el 0 sin resolver, asi que una variable con el
		// campo omitido nunca quedaba en el mismo bloque que otra del mismo
		// esclavo declarada explicita, duplicando una transaccion Modbus que
		// se podia haber leido en una sola. Resolver aca hace que todo lo
		// que vea esta variable de aca en adelante (agrupacion, poleo,
		// publicacion) vea siempre el valor ya resuelto.
		unit := v.Unit
		if unit == 0 {
			unit = d.Publish.Unit
		}
		nv := device.Variable{
			Name:  v.Name,
			Unit:  unit,
			FC:    v.FC,
			Addr:  v.Addr,
			Type:  device.DataType(v.Type),
			Order: device.ByteOrder(orString(v.Order, string(device.ABCD))),
			Scale: orFloat(v.Scale, 1),
			Units: v.Units,
		}
		if v.Witness != nil {
			nv.Witness = &device.Range{Min: v.Witness.Min, Max: v.Witness.Max}
		}
		d.Variables = append(d.Variables, nv)
	}
	if err := ValidateDevice(d); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return d, nil
}

// LoadDir carga todos los YAML de un directorio, en orden alfabetico, y valida
// el conjunto (choques de direcciones entre equipos que comparten unit).
func LoadDir(dir string) ([]*device.Device, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, fmt.Errorf("listando %s: %w", dir, err)
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		return nil, fmt.Errorf("no hay definiciones de equipo en %s", dir)
	}
	var devs []*device.Device
	for _, p := range paths {
		d, err := LoadDevice(p)
		if err != nil {
			return nil, err
		}
		devs = append(devs, d)
	}
	if err := ValidateSet(devs); err != nil {
		return nil, err
	}
	return devs, nil
}

func orDuration(v, def time.Duration) time.Duration {
	if v == 0 {
		return def
	}
	return v
}
func orString(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
func orFloat(v, def float64) float64 {
	if v == 0 {
		return def
	}
	return v
}
