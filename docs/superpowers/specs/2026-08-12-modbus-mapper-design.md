# modbus-mapper — diseño

> Reescritura en Go de una herramienta Python previa, como herramienta multiequipo.
> Fecha: 2026-08-12. Estado: implementado (v1). Este documento es el registro
> de las decisiones de diseño tal como se tomaron, no una referencia viva; se
> enmendó puntualmente donde la implementación terminó distinta (offset de
> protocolo por espacio de direcciones, estado inicial "no alcanzable",
> `/api/salud` y verificación continua del testigo) — ver `README.md` para el
> comportamiento actual completo y `CLAUDE.md` para los gotchas aprendidos.

## Por qué

La versión anterior en Python resolvió bien su problema: poleaba un equipo,
toleraba sus microcortes y le daba al SCADA un mapa limpio. Pero quedó atada a
ese único equipo (sus variables estaban cableadas en el código y en una máscara
de 16 bits), y agregar un equipo nuevo significaba editar código.

Ya hay más equipos esperando además de los dos que entran en el alcance de este
diseño, cada uno con su propio mapa Modbus, sin relación entre sí más que
compartir el protocolo. Además el despliegue arrastra un entorno Python con su
librería cliente Modbus, que obliga a tener Python y su gestor de paquetes en
cada máquina donde se quiera correr.

Dos objetivos, entonces: **multiequipo declarativo** y **un binario portable**.

## Objetivos

- Agregar un equipo nuevo escribiendo un archivo YAML, sin recompilar ni tener Go
  instalado en la máquina de destino.
- Un único binario estático, sin runtime ni dependencias, que corra en Linux
  (destino típico de despliegue), macOS (desarrollo) y Windows.
- Paridad de comportamiento con la versión Python: nada de lo aprendido a los
  golpes se pierde en la traducción.
- Migración sin que el SCADA se entere.

## No objetivos (v1)

- El subcomando `probe` (descubrimiento y validación de equipos nuevos). El
  formato YAML nace preparado para alimentarlo, pero no entra en v1.
- La generación de artefactos de configuración de SCADA (UDT, planillas de tags)
  desde el YAML. Mismo caso.
- Equipos adicionales más allá de los dos elegidos para v1. El diseño los
  soporta; se agregan cuando haga falta escribiendo su YAML.
- Cualquier capacidad de **escritura** Modbus. Ver "Solo lectura, por
  construcción".

## Decisiones tomadas

| Decisión | Elegida | Por qué |
|---|---|---|
| Alcance del binario | Un binario, subcomandos (`serve` ahora, `probe` después) | Lo descubierto explorando un equipo alimenta directo a la configuración que lo polea |
| Definición de equipo | YAML declarativo, uno por equipo | Agregar equipo = escribir un archivo. Sin recompilar, sin Go en la máquina de destino |
| Publicación | Unit ID **configurable por equipo**, con dirección base explícita | Pedido explícito: poder poner todos los equipos bajo un mismo unit ID |
| Migración | En paralelo, comparar, después cambiar | Hay producción andando que alimenta cálculos aguas abajo |
| Arquitectura | Runtime genérico, cero código específico por equipo | Un solo camino de código: los gotchas se arreglan una vez para todos |
| Servidor Modbus | Propio, ~200 líneas, solo lectura | Seguridad de planta y control del socket (ver abajo) |
| Alcance v1 | Núcleo con paridad de los dos equipos de ejemplo | Dos equipos deliberadamente opuestos validan el formato |

## Arquitectura

Un proceso. Una goroutine de poleo por equipo. Un datastore compartido en
memoria. Tres consumidores de ese datastore.

```
    ejemplo-ambiental.yaml   ejemplo-protecciones.yaml
          │                    │
     ┌────▼────┐          ┌────▼────┐
     │ poller  │          │ poller  │   una goroutine por equipo, con su
     │  AMB    │          │  PROT   │   cliente TCP y su política propia
     └────┬────┘          └────┬────┘
          │                    │
          └────────┬───────────┘
                   ▼
            ┌─────────────┐
            │  datastore  │  mapa unificado (unit + base del YAML)
            │  unificado  │  + diagnóstico por equipo
            └──┬───┬───┬──┘
               │   │   │
     ┌─────────┘   │   └──────────┐
     ▼             ▼              ▼
  servidor      SQLite          HTTP
  Modbus TCP    cortes/         panel + API
  (solo         evidencia
   lecturas)
```

### Paquetes

| Paquete | Responsabilidad | Depende de |
|---|---|---|
| `cmd/modbus-mapper` | CLI: `serve`, `version` | todos |
| `internal/config` | Parseo y validación del YAML | `device` |
| `internal/device` | Modelo de equipo; decodificación de tipos y escalas | — |
| `internal/poller` | Ciclo de poleo, gracia, cortes, reconexión, watchdog | `device`, `store`, `history` |
| `internal/store` | Datastore unificado en memoria, con lock | `device` |
| `internal/mbserver` | Servidor Modbus TCP de solo lectura | `store` |
| `internal/history` | SQLite: cortes, evidencia, latido | — |
| `internal/web` | Panel HTML y API JSON | `store`, `history` |

El módulo Go es `github.com/juanandresdavila/modbus-mapper`; los paquetes de la
tabla son rutas relativas a la raíz del módulo.

El criterio de corte entre paquetes: `poller` es el único que hace I/O de red
hacia los equipos, `mbserver` es el único que atiende I/O de red desde el
SCADA, y `store` es la frontera entre ambos. `device` no depende de nada y es
donde vive toda la lógica de decodificación — es el paquete más fácil de
testear y el que más rinde tenerlo aislado.

### Solo lectura, por construcción

El servidor Modbus se escribe a mano en vez de tomar una librería. El MBAP header
son 7 bytes y solo hay que responder FC01, FC03 y FC04 desde un mapa en memoria.

La razón principal no es técnica sino de planta: **si el servidor no implementa
FC05/FC06/FC15/FC16, ninguna escritura puede atravesarlo**. En equipos reales
hay coils cableados a comandos: apertura y cierre de interruptores, arranque y
parada de motores, y similares — el equipo de ejemplo grande de este diseño
(`ejemplo-protecciones.yaml`) lo ejercita: sus coils representan el estado de
interruptores. Con un servidor que no sabe escribir, un tag mal configurado en
el SCADA no puede disparar un interruptor por construcción, no por disciplina
ni por revisión de código.

Las razones secundarias: control total del socket (un bug de la versión
anterior fue no poder controlar el socket desde afuera de la librería cliente
Python, ver más abajo), y que las librerías de *servidor* Modbus en Go están
bastante menos maduras que las de cliente. Del lado cliente sí se usa una
librería probada.

Toda petición de escritura recibe excepción 1 (Illegal Function) y se registra en
el log como anomalía: que el SCADA intente escribir es señal de configuración mal
hecha y hay que enterarse.

## Formato del YAML

Un archivo por equipo en `equipos/`. El orden de la lista de variables es el orden
de publicación en modo compacto.

Los dos ejemplos de abajo son equipos inventados, elegidos para ser
deliberadamente opuestos y ejercitar las mismas capacidades que los equipos
reales de cualquier instalación: uno chico con una mezcla simple de tipos, y
uno grande y frágil con coils y límites de conexión.

### `equipos/ejemplo-ambiental.yaml`

Equipo chico: pocas variables, mezcla de enteros con escala y float32, varios
esclavos internos detrás de un gateway (un patrón común en estaciones de
sensores), publicado en modo **compacto**, con período de gracia porque tiene
microcortes previstos.

```yaml
equipo:
  nombre: AMB
  descripcion: Sensor ambiental (gateway con varios esclavos internos)

conexion:
  host: 192.0.2.10
  puerto: 502
  timeout: 2s
  reintentos: 0          # gotcha de la versión anterior: los reintentos internos inflan el ciclo

poleo:
  intervalo: 1s
  gracia: 5s             # microcortes previstos de ~5 s
  watchdog: 60s

publicar:
  unit: 1
  modo: compacto
  base: 0
  diagnostico: 30        # epoch(30-31) + mascara(32) + ciclo(33) + fallas(34) + estado(35)

variables:
  - {nombre: Luminosidad_1,     unit: 10, fc: 3, addr: 0,   tipo: int16,   escala: 0.1,  unidad: klux}
  - {nombre: Luminosidad_2,     unit: 11, fc: 3, addr: 0,   tipo: int16,   escala: 0.1,  unidad: klux}
  - {nombre: Radiacion_Horiz,   unit: 12, fc: 3, addr: 516, tipo: float32, orden: ABCD,  unidad: W/m2}
  - {nombre: Radiacion_Incl,    unit: 13, fc: 3, addr: 516, tipo: float32, orden: ABCD,  unidad: W/m2}
  - {nombre: Temp_1,            unit: 14, fc: 3, addr: 1,   tipo: int16,   escala: 0.01, unidad: C}
  - {nombre: Temp_2,            unit: 14, fc: 3, addr: 7,   tipo: int16,   escala: 0.01, unidad: C}
  - {nombre: Temp_3,            unit: 14, fc: 3, addr: 13,  tipo: int16,   escala: 0.01, unidad: C}
  - {nombre: Temp_4,            unit: 14, fc: 3, addr: 19,  tipo: int16,   escala: 0.01, unidad: C}
  - {nombre: VientoVelocidad,   unit: 15, fc: 3, addr: 4,   tipo: float32, orden: ABCD,  unidad: m/s}
  - {nombre: VientoDireccion,   unit: 15, fc: 3, addr: 2,   tipo: float32, orden: ABCD,  unidad: deg}
  - {nombre: PresionAtm,        unit: 15, fc: 3, addr: 8,   tipo: float32, orden: ABCD,  unidad: hPa}
  - {nombre: HumedadAtm,        unit: 15, fc: 3, addr: 10,  tipo: float32, orden: ABCD,  unidad: pct}
  - {nombre: TempAmbiente,      unit: 15, fc: 3, addr: 12,  tipo: float32, orden: ABCD,  unidad: C}
  - {nombre: LluviaTotal,       unit: 15, fc: 3, addr: 16,  tipo: float32, orden: ABCD,  unidad: mm}
  - {nombre: LluviaHoraria,     unit: 15, fc: 3, addr: 18,  tipo: float32, orden: ABCD,  unidad: mm/h}
```

Publicado en modo compacto desde base 0, esto reproduce el mapa **al registro
exacto** de un equipo ya desplegado: cada variable Float32 cae en `2 * índice`,
es decir 0-29, con el diagnóstico a partir de 30. Es lo que permite que la
configuración que un cliente SCADA ya tiene cargada siga funcionando sin tocar
nada — el caso de uso que motiva el modo compacto.

### `equipos/ejemplo-protecciones.yaml`

Equipo grande y frágil: muchas variables, **coils además de holding
registers**, publicado en modo **espejo**, sin gracia (no tiene microcortes
previstos, es un equipo de protecciones y no hay razón para enmascarar sus
fallas), con límite de conexiones por minuto y una variable testigo.

```yaml
equipo:
  nombre: PROT
  descripcion: Analizador de energía con protecciones eléctricas

conexion:
  host: 192.0.2.11
  puerto: 502
  timeout: 3s
  reintentos: 0
  # hay equipos que no toleran el churn de conexiones (ver Gotchas de campo):
  conexiones_por_minuto_max: 6
  backoff: {inicial: 5s, maximo: 5m}

poleo:
  intervalo: 5s
  gracia: 0s
  watchdog: 120s

lectura:
  # El fabricante numera coils y holding registers en dos tablas separadas
  # (la convención Modicon: 0xxxx para coils, 4xxxx para holding), cada una
  # con su propio desplazamiento a la dirección de protocolo -- ver "Offset
  # de protocolo, por espacio de direcciones" más abajo. offset_protocolo (el
  # general) sigue existiendo como default para cuando un equipo no necesita
  # distinguir los dos espacios.
  offset_protocolo_bits: -1          # coil 1 (fabricante, 1-based) -> registro 0
  offset_protocolo_registros: -40000 # HR 40000+ -> registro 0 del protocolo

publicar:
  unit: 1                    # mismo unit que el sensor ambiental
  modo: espejo
  diagnostico: 41000

variables:
  - {nombre: I_L1,  fc: 3, addr: 40000, tipo: float32, orden: ABCD, unidad: A}
  - {nombre: V_L1N, fc: 3, addr: 40012, tipo: float32, orden: ABCD, unidad: V}
  - {nombre: F,     fc: 3, addr: 40048, tipo: float32, orden: ABCD, unidad: Hz,
     testigo: {min: 45, max: 55}}
  - {nombre: Interruptor_A_Cerrado, fc: 1, addr: 1, tipo: bool}
  # ... 80 floats + 139 coils más, con la misma estructura, transcritos de la
  # planilla del fabricante -- ver equipos/ejemplo-proteccion.yaml para el
  # archivo real y completo
```

### Campos

**`conexion`** — `host`, `puerto`, `timeout`, `reintentos` (default 0),
`conexiones_por_minuto_max` (limita el ritmo de reconexión para equipos frágiles),
`backoff` (espera creciente entre reintentos de conexión).

**`poleo`** — `intervalo`, `gracia` (fallas más cortas que esto se consideran
microcortes previstos), `watchdog` (sin ninguna lectura buena por este tiempo, se
recrea el cliente entero).

**`lectura`** — `offset_protocolo` (general). Permite escribir las direcciones
tal como las da el fabricante y ajustar la convención en un solo lugar.

**Offset de protocolo, por espacio de direcciones.** Un único offset por
equipo no alcanza cuando el fabricante numera coils/entradas discretas
(`fc=1`/`fc=2`) y holding/input registers (`fc=3`/`fc=4`) en tablas separadas,
cada una con su propia convención — el caso del equipo de protecciones de
abajo, cuyos coils se numeran desde `1` en su propia tabla mientras sus
holding registers vienen con el offset `-40000` clásico: con un solo offset,
lo que sirve para uno dificulta al otro (los coils quedarían en dirección
negativa). Por eso `lectura` admite además `offset_protocolo_bits` (pisa al
general para `fc=1`/`fc=2`) y `offset_protocolo_registros` (pisa al general
para `fc=3`/`fc=4`); el que corresponda según el espacio de la variable se
suma a `addr` antes de armar el frame. Un equipo que solo declara el general
—como el sensor ambiental de arriba— resuelve el mismo offset para cualquier
variable, sea de bits o de registros: es el comportamiento de antes de que
existieran los dos campos específicos, preservado por compatibilidad.

**`publicar`** — `unit`, `modo`, `base` (solo en compacto), `diagnostico`.

**`variables`** — `nombre`, `unit` (default: el del equipo), `fc` (1 coils, 2
entradas discretas, 3 holding o 4 input registers), `addr`, `tipo` (`int16`,
`uint16`, `int32`, `uint32`, `float32`, `bool`),
`orden` (`ABCD` big-endian por defecto, `CDAB` word-swapped, `DCBA`),
`escala` (default 1.0), `unidad`, y `testigo` opcional.

### Los dos modos de publicación

| Modo | Qué hace | Para qué |
|---|---|---|
| `compacto` | Reasigna todo contiguo desde `base`, en el orden de la lista | Un equipo que ya está en producción con ese layout, y que el SCADA trae en una sola lectura en bloque |
| `espejo` | Publica en la misma dirección que el equipo original (más `offset_protocolo` si corresponde) | Un equipo grande cuya configuración de SCADA ya apunta a direcciones específicas: con espejo sigue sirviendo sin rehacer cientos de tags |

En espejo, los `bool` se republican como **coils** (espacio de direcciones propio
de Modbus, dentro del mismo unit), así las direcciones de coil que ya tiene
cargadas un cliente caen donde deben.

### Validación al arrancar

`config` rechaza el arranque, con mensaje explícito, ante:

1. **Choque de direcciones** entre equipos que comparten unit ID. Es la
   contrapartida necesaria de haber elegido un unit compartido: el programa avisa
   en el arranque en vez de que se descubra por un valor raro en una pantalla.
2. **Solapamiento del bloque de diagnóstico** con variables publicadas.
3. Tipos, órdenes de bytes o funciones desconocidas; `fc` de escritura.
4. `base` o `diagnostico` fuera del rango 0-65535, o bloque que se pasa del final.

Y **`testigo`**, que no es una validación de arranque sino una guarda que se
sostiene en el tiempo: si una variable declara rango plausible, **cada
lectura de cada ciclo** —no solo la primera tras arrancar— se descarta y
queda un error ruidoso en el log mientras el valor decodificado caiga fuera de
ese rango. Repetir el chequeo en todos los ciclos (en vez de una bandera
"ya verificada" que lo apague después del primero) es deliberado: la
salvaguarda tiene que seguir activa ante una reconexión con el offset mal
cambiado a mitad de operación, que es exactamente el momento en que más hace
falta. Es la verificación que ya se usa en integraciones de campo ("verificar
con un registro conocido antes de dar por buena la carga"), automatizada y
sostenida. Evita publicar basura por un offset mal elegido, se descubra al
arrancar o mucho después.

## Modelo de datos y flujo

### Bloque de diagnóstico por equipo

La máscara de 16 bits del gateway actual no escala: el equipo de protecciones
del ejemplo tiene 219 variables (80 floats + 139 coils). Cada equipo publica su
propio bloque en `publicar.diagnostico`:

| Offset | Tipo | Contenido |
|---|---|---|
| +0..1 | UInt32 | epoch UTC del último ciclo terminado |
| +2 | UInt16 | máscara de validez, primeros 16 bits (bit i = variable i OK) |
| +3 | UInt16 | contador de ciclos (rolling) |
| +4 | UInt16 | cantidad de variables en falla |
| +5 | UInt16 | estado: 0 OK, 1 parcial, 2 total, 3 equipo no alcanzable |
| +6.. | UInt16[] | resto de la máscara, `ceil(n/16) - 1` registros, solo si n > 16 |

**El orden de los primeros cuatro registros no es arbitrario: replica
exactamente el bloque de diagnóstico de un equipo ya desplegado** (epoch en
30-31, máscara en 32, ciclo en 33). En el ejemplo del sensor ambiental, las
direcciones 0 a 33 conservan exactamente el significado que tendrían en un
despliegue existente — que es lo que hace cierta la promesa de que el SCADA no
se entera de la migración — y los campos nuevos aparecen en 34 y 35, después de
todo lo que una configuración previa ya lee. El bloque pasa de 34 a 36
registros, pero solo crece hacia adelante: nada de lo existente se mueve. Las
máscaras de equipos con más de 16 variables se extienden igual, a partir de +6.

Los registros +4 y +5 sirven para alarmas en el SCADA sin tener que desarmar
bitmasks. El epoch permite calcular la edad del dato, que es la otra mitad de
la alarma pendiente (dato inválido y dato viejo).

**Antes de completar su primer ciclo, un equipo publica estado `3` (no
alcanzable), no `0` (OK).** El cero-valor de `estado` en memoria coincide
numéricamente con OK; sin este cuidado explícito, un equipo recién arrancado
—o uno mal configurado que nunca logra conectar— se vería sano en el mapa
hasta su primer ciclo bueno, exactamente lo que "Manejo de errores" busca
evitar en general. El datastore reserva cada equipo como no alcanzable desde
que se crea, y solo pasa a OK/parcial/total cuando termina su primer ciclo
real.

### Ciclo de poleo

Por equipo, cada `intervalo`:

1. Si no hay conexión, conectar (respetando `backoff` y
   `conexiones_por_minuto_max`). Si falla: máscara cruda 0, estado 3.
2. Agrupar las variables en **lecturas en bloque** por (unit, fc) y direcciones
   contiguas. Política de planta: minimizar transacciones Modbus.
3. Distinguir dos clases de error, como hacía la versión anterior:
   - **LinkDown** (timeout, socket muerto): aborta el ciclo entero y **cierra el
     socket a mano** para reconectar en el siguiente. No se intentan las demás
     variables.
   - **SlaveError** (excepción Modbus de una variable): baja el bit de esa
     variable y el ciclo sigue.
4. Aplicar gracia → máscara efectiva.
5. Publicar en el datastore: variables (reteniendo último valor bueno ante falla)
   + bloque de diagnóstico.
6. Historia: latido siempre; evidencia solo si hubo falla; cortes según
   corresponda.

**Retener el último valor bueno** ante falla, nunca publicar 0 ni NaN, es una
decisión heredada y deliberada: los cálculos aguas abajo se ensucian con ceros
espurios. La validez se señaliza aparte, en el bloque de diagnóstico.

### Gracia, microcortes y cortes

La máquina de estados se porta tal cual, con el mismo vocabulario:

- Falla que dura **≤ `gracia`**: microcorte previsto. La máscara efectiva queda
  intacta (se sigue publicando el último valor como válido), no se abre corte, y
  al recuperarse se anota una fila en `cortes` con `tipo='microcorte'`.
- Falla que **supera la gracia**: se abre un corte real, con `inicio`
  **retroactivo** al momento en que empezó a fallar, no a cuando venció la gracia.
  Si el episodio escala a corte real, no se anota además como microcorte.
- Tipos de corte: `total` (toda la máscara caída), `parcial`, `microcorte`,
  `gateway` (detectado al arrancar, comparando el latido contra la hora actual).
- La evidencia en `lecturas` guarda la **máscara cruda**, sin gracia, a propósito:
  es lo que permite cuantificar los microcortes.

`gracia: 0` desactiva el mecanismo, que es lo correcto para el equipo de
protecciones del ejemplo: sus microcortes no están documentados como previstos
y no hay razón para enmascarar fallas de un equipo de protecciones.

## Persistencia

SQLite en WAL. Un archivo por instalación, no por equipo, con una columna
`equipo` que discrimina.

```sql
CREATE TABLE cortes (
  id INTEGER PRIMARY KEY, equipo TEXT NOT NULL, inicio TEXT NOT NULL,
  fin TEXT, tipo TEXT NOT NULL, variables TEXT, ciclos INTEGER
);
CREATE TABLE evidencia (           -- solo ciclos con falla, máscara cruda
  ts TEXT NOT NULL, equipo TEXT NOT NULL, ciclo INTEGER,
  mascara BLOB, valores TEXT       -- JSON: {nombre: valor}
);
CREATE TABLE estado (              -- latido, una fila por equipo, no crece
  equipo TEXT PRIMARY KEY, last_ts TEXT, last_cycle INTEGER
);
```

Dos cambios respecto del esquema de la versión anterior, ambos forzados por el
multiequipo: `evidencia` guarda los valores como JSON en vez de una columna por
variable (219 columnas no es un esquema), y la máscara pasa a BLOB porque no
entra en un entero.

El gateway sigue historizando **solo los ciclos con falla**. Los valores en
régimen normal los historiza el SCADA: a 1 poleo/s eran ~31 M filas/año.

La migración de una base histórica existente no se automatiza. La base anterior
se conserva como archivo de evidencia histórica y el binario Go arranca una
base nueva; durante la comparación en paralelo van a convivir las dos igual.

## HTTP

Mismos endpoints que la versión anterior, con el equipo como dimensión nueva:

| Ruta | Qué da |
|---|---|
| `/` | Panel en vivo, ahora con una sección por equipo |
| `/api/values` | JSON con valores, máscara, ciclo, edad del dato y stats por equipo |
| `/cortes` | Pantalla de cortes, filtrable por equipo |
| `/api/cortes` | JSON de cortes, últimos 200, con `equipo` |
| `/api/salud` | **Nuevo**: resumen por equipo (estado, edad del dato, reconexiones) |

`/api/salud` existe para que el día que se haga la alarma no dependa
exclusivamente del SCADA: un chequeo externo puede pegarle a un endpoint y
saber si algo dejó de actualizarse.

Por equipo, la respuesta combina dos señales para distinguir explícitamente
"nunca respondió" de "está sano": un campo booleano (`datos_ok`) que es cierto
solo si el equipo ya completó al menos un ciclo **y** ese ciclo fue OK, y un
centinela de edad del dato (`edad_dato_s`) que vale `-1` mientras no haya
ningún ciclo publicado todavía, y a partir del primer ciclo pasa a ser la
antigüedad real del último dato en segundos. Sin el centinela, un equipo que
jamás completó un ciclo (epoch en su cero-valor) y uno que lo hizo hace
segundos son indistinguibles con solo restar `now - epoch`; con el centinela,
`edad_dato_s == -1` sostenido es la firma inequívoca de "nunca respondió",
distinta de una edad que crece porque dejó de responder después de haber
respondido antes.

Los HTML se embeben en el binario con `go:embed`. Sigue siendo un solo archivo
para copiar al destino de despliegue.

## Manejo de errores

El principio que ordena todo esto viene de un incidente real de la versión
anterior: un cliente Modbus síncrono que ante timeouts no cerraba el socket
dejó al gateway publicando "todo OK" durante horas sobre una conexión muerta.

**Ningún fallo puede resultar en publicar datos viejos como si fueran frescos.**

- Una goroutine de poleo **no puede morir en silencio**. El `recover()` va dentro
  del loop, y si el poleo de un equipo muere, ese equipo pasa a estado 3 y su
  máscara a 0 — nunca queda congelado publicando el último valor como válido.
- El watchdog recrea el cliente entero si pasa `watchdog` sin ninguna lectura
  buena. Es la red por si aparece otra forma de socket zombi que hoy no conocemos.
- Un equipo caído **no afecta a los demás**: cada poller tiene su goroutine, su
  cliente y su estado.
- Fallos de SQLite se registran y no interrumpen el poleo ni la publicación:
  perder evidencia es malo, dejar de darle datos al SCADA es peor.
- El servidor Modbus y el HTTP sirven siempre lo que haya en el datastore, con su
  bloque de diagnóstico. Que el dato sea viejo se comunica por el epoch y el
  estado, nunca ocultando.

## Testing

Tres niveles. La clave del diseño testeable ya estaba en la versión anterior y
se conserva: el paso que procesa un ciclo **no hace I/O de red** y recibe la
máscara cruda y el timestamp como parámetros.

1. **Unitarios sin red** — decodificación de tipos y órdenes de bytes contra
   vectores conocidos; validación de config (choques de direcciones, testigos);
   agrupación de variables en bloques contiguos; y sobre todo la máquina de
   estados de cortes, alimentada con secuencias sintéticas de máscaras y tiempos.
   Los casos de los tests de la máquina de cortes de la versión anterior se
   portan tal cual: microcorte simple, multi-variable, y escalada a corte real.

2. **Integración contra equipo falso** — un servidor Modbus de prueba, en el mismo
   binario de tests, que simula los dos equipos de ejemplo. Permite reproducir lo
   que ya se prueba hoy con un equipo falso: cortar el enlace, verificar que
   se recupera en ~1 s, que el corte se registra con el inicio correcto y que el
   ciclo sigue avanzando. Nunca se testea contra equipos reales.

3. **Comparación en paralelo** — el binario Go poleando un equipo real desde el
   destino de despliegue, en paralelo con la versión anterior, comparando
   valores publicados y cortes registrados. Es la verificación final y la
   condición para migrar.

## Migración y despliegue

Guía general para introducir modbus-mapper donde ya hay un gateway corriendo
(la versión Python, u otro) alimentando un SCADA en producción, sin que el
SCADA note el cambio.

1. Correr el binario Go en la misma máquina o una nueva, en un puerto Modbus
   distinto del que usa el gateway existente (por ejemplo 5021 si el actual usa
   5020), poleando los mismos equipos, con su propio HTTP en otro puerto y su
   propia base SQLite. El gateway anterior sigue intacto, alimentando al SCADA
   sin cambios.
2. Comparar en paralelo durante un tiempo razonable: valores publicados, cortes
   detectados, microcortes contados, reconexiones. La condición para migrar es
   que coincidan.
3. Cuando coincidan, parar el proceso anterior y hacer que modbus-mapper tome el
   puerto que el SCADA ya está consultando, con el mismo unit y el mismo layout
   de registros. El SCADA no se entera: mismo protocolo, mismo mapa, mismo
   puerto — solo cambió el proceso del otro lado.
4. Cada equipo nuevo se agrega recién después de que los existentes estén
   migrados y estables, y arranca en modo observación (poleo y registro, sin que
   el SCADA consuma sus tags todavía) antes de exponerlo.

El binario se compila en cualquier máquina de desarrollo y se copia al destino,
o se compila ahí mismo — con Go es `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go
build`. Como servicio administrado por el sistema (systemd u otro): usuario
propio, despliegue sin privilegios elevados salvo para reiniciar el servicio,
y la versión anterior se puede mantener en el árbol hasta que la migración esté
cerrada, para tener rollback fácil.

## Riesgos abiertos

**El formato YAML tiene que ser expresivo de entrada, no solo de salida.** Hoy
cubre el caso general (`unit`, `fc`, `addr`, `tipo`, `escala`, orden de bytes),
pero equipos reales van a traer variantes que no están contempladas — bits
empaquetados dentro de un mismo registro, direccionamiento no lineal, framing
no estándar — y cada una es una decisión de diseño nueva, no un parche al
parser. El subcomando `probe` (no objetivo de v1) es la apuesta a que ese
descubrimiento alimente el formato en vez de bifurcarlo.

**Hay equipos frágiles ante el churn de conexiones.** `conexiones_por_minuto_max`
y `backoff` existen por eso, pero los valores que traiga un YAML nuevo son una
estimación inicial: no hay un número universal que sirva para todos los
equipos, y hay que ajustarlos con evidencia de campo, equipo por equipo.

**La librería cliente Modbus para Go está sin elegir.** Criterios: mantenimiento
activo, control explícito de timeouts, y que exponga las excepciones Modbus
diferenciadas de los errores de socket — sin esa distinción no se puede separar
`LinkDown` de `SlaveError`, que es el corazón del arreglo descripto en "Manejo
de errores".

## Lo que este diseño sigue sin resolver

La alarma. En la versión anterior, un corte de comunicación de horas se
descubrió tarde porque nadie se enteró a tiempo — es el mismo incidente que
motiva la sección "Manejo de errores". Este diseño no lo resuelve: agrega
`/api/salud` y los registros de estado y epoch para que sea fácil de construir,
pero la alarma en el SCADA sobre datos inválidos o datos con demasiada
antigüedad sigue siendo el pendiente más importante del proyecto, y es
independiente de esta reescritura.
