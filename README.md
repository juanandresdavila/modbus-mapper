# modbus-mapper

Gateway Modbus TCP multiequipo, declarativo y de solo lectura: polea N equipos
de campo según lo que digan sus archivos YAML, tolera sus fallas sin ensuciar
los datos, y republica todo en un mapa unificado que un SCADA lee como si
fuera un único esclavo prolijo.

## Por qué existe

En una planta industrial es común terminar con varios equipos Modbus —
estaciones de sensores, relés de protección, analizadores de energía — cada
uno con su propio mapa de registros, su propia fragilidad y su propia forma de
fallar. Poleá cada uno por separado desde el SCADA y terminás con tags que
apuntan directo al equipo: cuando ese equipo tiene un mal día (un timeout, un
microcorte, un socket que se cuelga), el problema se propaga tal cual a las
pantallas y a los cálculos que dependen de esos valores.

modbus-mapper se para en el medio. De cada equipo lee sus variables, retiene
el último valor bueno cuando una lectura falla (nunca publica 0 ni NaN — eso
ensucia promedios y cálculos aguas abajo sin que nadie lo note), y republica
todo en un mapa único con su propio bloque de diagnóstico por equipo. El SCADA
deja de hablarle a cada equipo de campo directamente y le habla a un solo
proceso confiable, que además le dice cuándo un dato no es confiable en vez de
dejar que lo adivine.

Nace de reescribir en Go una herramienta Python que hacía esto mismo para un
único equipo, cableado en el código. El objetivo de esta versión es que
agregar un equipo sea escribir un archivo, no tocar una línea de código ni
recompilar nada.

## Cómo se agrega un equipo

Un equipo nuevo es un archivo YAML en `equipos/`. El runtime no conoce ninguna
marca ni modelo: todo lo que un equipo necesita — cómo conectarse, qué leer,
cómo publicarlo — se describe ahí. No hay drivers específicos por equipo, y si
un equipo real necesita algo que el formato no expresa todavía, esa capacidad
se agrega al runtime (para que quede disponible para todos), nunca como un
camino de código aparte para ese equipo.

La referencia real y ejecutable del formato son los dos equipos de ejemplo que
ya están en el repo — léelos antes de escribir uno propio, son la
documentación viva del formato:

- **`equipos/ejemplo-ambiental.yaml`** — equipo chico: pocas variables,
  mezcla de enteros escalados y float32, varios esclavos internos detrás de
  un mismo gateway de campo (`unit: 10`, `11`, `12`... por variable — un
  patrón común en estaciones de sensores), publicado en modo **compacto**,
  con período de gracia porque tiene microcortes previstos por diseño.
- **`equipos/ejemplo-proteccion.yaml`** — equipo grande y frágil: muchas
  variables, coils además de holding registers numerados en tablas de
  fabricante separadas (la convención Modicon clásica), publicado en modo
  **espejo**, sin gracia, con límite de conexiones por minuto y una variable
  testigo que valida el offset de direcciones.

Entre los dos ejercitan todas las capacidades del formato. Un equipo real casi
siempre se parece más a uno de estos dos que a algo nuevo.

### Estructura del YAML

```yaml
equipo:
  nombre: AMB                    # identificador corto, único entre los equipos cargados
  descripcion: ...

conexion:
  host: 192.0.2.10
  puerto: 502
  timeout: 2s
  reintentos: 0                  # los reintentos internos del cliente inflan el ciclo: van en 0
  conexiones_por_minuto_max: 6   # opcional: limita el churn de conexiones en equipos fragiles
  backoff: {inicial: 5s, maximo: 5m}   # opcional: espera creciente entre intentos fallidos

poleo:
  intervalo: 1s
  gracia: 5s                     # opcional: fallas mas cortas que esto se tratan como microcorte previsto
  watchdog: 60s                  # sin ninguna lectura buena en este tiempo, se recrea el cliente entero

lectura:
  offset_protocolo: -1                 # opcional, general: se suma a addr antes de armar el frame
  offset_protocolo_bits: -1            # opcional: pisa al general para fc=1 y fc=2 (coils y entradas discretas)
  offset_protocolo_registros: -40000   # opcional: pisa al general para fc=3 y fc=4 (holding e input registers)

publicar:
  unit: 1
  modo: compacto        # compacto | espejo
  base: 0                # solo en modo compacto
  diagnostico: 10         # direccion base del bloque de diagnostico de este equipo

variables:
  - {nombre: Temp_1, unit: 14, fc: 3, addr: 1, tipo: int16, escala: 0.01, unidad: C}
  - {nombre: F, fc: 3, addr: 40048, tipo: float32, orden: ABCD, unidad: Hz,
     testigo: {min: 45, max: 55}}
```

`poleo.gracia` es una protección **por variable**, para microcortes previstos
de una variable puntual: mientras la falla dure menos que `gracia`, se sigue
publicando el último valor bueno como válido y el episodio queda anotado como
microcorte (no como corte). No aplica en dos casos, a propósito: cuando el
equipo entero está inalcanzable (enlace caído, o nunca se logró conectar —
ahí no hay "una variable fallando", está caído el equipo completo) ni antes
de la primera lectura buena de cualquier variable (sin ningún valor bueno
retenido todavía, "seguir publicando el último valor" no tiene con qué
cumplirse).

Campos de cada variable:

| Campo | Significado |
|---|---|
| `nombre` | Único dentro del equipo. Es el nombre que exponen `/api/values` y la evidencia guardada en la base. |
| `unit` | Esclavo Modbus de esa variable puntual. Si se omite, se usa el `unit` de `publicar` — pero un gateway de campo con varios esclavos internos detrás (como el ejemplo ambiental) declara uno distinto por variable. |
| `fc` | Función Modbus: `1` (coils), `2` (entradas discretas), `3` (holding registers) o `4` (input registers). `5`, `6`, `15` y `16` (las funciones de escritura) se rechazan al cargar el YAML — ver "Por qué el gateway no escribe". |
| `addr` | Dirección tal como la da el fabricante, sin convertir. Para eso existe `offset_protocolo`. |
| `tipo` | `int16`, `uint16`, `int32`, `uint32`, `float32` o `bool`. |
| `orden` | Orden de bytes de los tipos de 32 bits: `ABCD` (big-endian, palabra alta primero — el default y el más común), `CDAB` (word-swapped) o `DCBA`. |
| `escala` | Multiplicador aplicado al valor crudo. Default `1.0`. |
| `unidad` | Solo informativa. |
| `testigo` | Opcional: `{min, max}`. Ver más abajo. |

### El offset de protocolo, por espacio de direcciones

Los fabricantes documentan direcciones en convenciones distintas — el mismo
registro puede aparecer como `40048`, `40047` o `48` según quién escriba la
planilla — y a veces coils y holding registers se numeran en tablas
completamente separadas (la convención Modicon: coils desde `1`, holding
registers desde `40001`). `offset_protocolo` existe para transcribir la
dirección tal cual la da el fabricante y ajustar la convención en un solo
lugar, sin tocar `addr`.

Un equipo puede necesitar un ajuste distinto para cada espacio de direcciones
— es el caso del ejemplo de protecciones, cuyos coils se numeran desde `1` en
su propia tabla mientras sus holding registers vienen con el offset `40000`
clásico. Por eso hay dos campos específicos, `offset_protocolo_bits` (para
`fc=1` y `fc=2`) y `offset_protocolo_registros` (para `fc=3` y `fc=4`), además
del general. La regla de resolución es: si el equipo declaró el campo
específico del espacio de esa variable, se usa ese; si no, se cae al general
(`offset_protocolo`). Un equipo que solo declara el general —el caso más
común— resuelve el mismo offset para cualquier variable, sea de bits o de
registros, tal como se esperaría.

### La variable testigo

Un `testigo: {min, max}` declara el rango plausible de una variable conocida
(una frecuencia de línea tiene que dar cerca de 50 o 60 Hz). **Se verifica en
cada ciclo, no solo al arrancar**: mientras el valor decodificado caiga fuera
de rango, esa lectura se descarta (no se publica un valor que se sabe mal) y
queda un `VARIABLE TESTIGO FUERA DE RANGO` en el log pidiendo revisar el
offset. Es la forma automatizada de algo que ya se hacía a mano en
integraciones de campo — verificar contra un registro conocido antes de dar
por buena la carga — y sostenerlo en cada ciclo (no solo el primero) es lo que
evita que una reconexión con un offset mal cambiado a mitad de operación pase
desapercibida.

### Validación al arrancar

El programa rechaza el arranque, con un mensaje explícito, si algún equipo
tiene: direcciones que chocan con otro equipo que comparte `unit` (los coils y
los holding registers se chequean por separado, porque son espacios
independientes), el bloque de diagnóstico solapado con una variable publicada,
un tipo, orden de bytes o función Modbus desconocidos, una función de
escritura, o una dirección que se sale de `[0, 65535]` después de aplicar el
offset — tanto la dirección de **lectura** (`addr` + `offset_protocolo`) como
la de **publicación** (`publicar.base` en modo compacto, y el propio
`publicar.diagnostico` con su bloque) se validan: una base o un diagnóstico
demasiado cerca del tope de 65535 se rechaza en vez de envolver en silencio y
terminar publicando una variable — o el bloque de diagnóstico entero — encima
de otra.

## Compilar y correr

```bash
make test       # go test ./...
make build      # binario para la plataforma actual, en bin/modbus-mapper
make linux      # binario estatico para Linux amd64 (CGO_ENABLED=0), para el destino de despliegue
make hooks      # instala el hook de pre-commit -- correlo una vez al clonar
```

`make linux` es la compilación cruzada: da igual desde qué sistema operativo
se compile, el resultado es un binario estático de Linux sin runtime ni
dependencias dinámicas, que alcanza con copiar al servidor. Es justamente la
razón de estar en Go en vez de Python: nada de instalar un intérprete ni un
gestor de paquetes en el destino.

Correr localmente, contra los equipos de ejemplo:

```bash
./bin/modbus-mapper serve --equipos equipos --listen-port 5020 --http-port 8080
```

Flags de `serve`:

| Flag | Default | Qué hace |
|---|---|---|
| `--equipos` | `equipos` | Directorio con los YAML de equipo (se cargan todos los `*.yaml`, en orden alfabético) |
| `--listen-port` | `5020` | Puerto del servidor Modbus TCP unificado (solo lectura) |
| `--http-port` | `8080` | Puerto del panel HTTP y la API JSON |
| `--db` | `data/modbus_mapper.db` | Ruta de la base SQLite de cortes y evidencia |

`./bin/modbus-mapper version` imprime la versión (inyectada al compilar desde
`git describe`, vía el Makefile).

### Instalar como servicio

`deploy/modbus-mapper.service` es un unit de systemd genérico: no asume ningún
usuario, ruta ni puerto de una instalación concreta en particular, y las
instrucciones de instalación completas están en su propio comentario. En
resumen: crear un usuario del sistema sin privilegios, copiar el binario y las
definiciones de equipo reales a `/opt/modbus-mapper`, copiar el unit a
`/etc/systemd/system/` y habilitarlo con `systemctl enable --now
modbus-mapper`.

## El mapa unificado

Cada equipo publica sus variables **contiguas**, todas como **Float32
escalado** (aunque el equipo real mezcle enteros con distintas escalas — el
SCADA no tiene que saber de tipos ni de escalas, un único tipo de dato en todo
el mapa), más un bloque de diagnóstico propio. Los `bool` se publican aparte,
en el espacio de coils.

En modo **compacto**, las variables se reasignan contiguas desde `publicar.base`,
en el orden en que aparecen en la lista — pensado para reproducir al registro
exacto el mapa de un equipo que ya está en producción, así la configuración
que el SCADA ya tiene cargada sigue funcionando sin tocar nada. En modo
**espejo**, cada variable se publica en su propia dirección original (más el
offset que corresponda) — pensado para equipos grandes cuya configuración de
SCADA ya apunta a direcciones específicas, sin tener que rehacer cientos de
tags.

### Bloque de diagnóstico

Cada equipo reserva `publicar.diagnostico` en adelante para su propio bloque:

| Offset | Tipo | Contenido |
|---|---|---|
| `+0..1` | UInt32 | Epoch UTC (segundos) del último ciclo de poleo terminado |
| `+2` | UInt16 | Máscara de validez, primeros 16 bits (bit *i* = variable *i* OK) |
| `+3` | UInt16 | Contador de ciclos (rolling, se desborda y sigue) |
| `+4` | UInt16 | Cantidad de variables en falla en el último ciclo |
| `+5` | UInt16 | Estado: `0` OK, `1` parcial, `2` total, `3` equipo no alcanzable |
| `+6..` | UInt16[] | Resto de la máscara, un registro más cada 16 variables extra — solo si el equipo tiene más de 16 |

Un equipo que **todavía no completó ningún ciclo de poleo** — recién
arrancado, o mal configurado y sin lograr conectar nunca — publica estado `3`
(no alcanzable), no `0` (OK). Es deliberado: el valor por defecto de este
campo en memoria coincide numéricamente con "OK", así que sin este cuidado un
equipo que jamás respondió se vería sano en el mapa hasta su primer ciclo
bueno. `+4` y `+5` están pensados para que una alarma en el SCADA no tenga que
desarmar la máscara bit a bit.

El epoch de `+0..1` es el **latido del gateway**: se actualiza en TODOS los
ciclos, terminen o no en una lectura buena — es la prueba de que el poller de
ese equipo sigue vivo, no de que el dato sea fresco. Es un contrato con el
SCADA (tags ya configurados leen este campo) y no se le cambia el
significado. Para medir la antigüedad real del dato — la otra mitad de la
alarma, que sí tiene que reflejar un equipo caído — usar `edad_dato_s` del
endpoint `/api/salud`, más abajo: son dos señales relacionadas pero
distintas, con dos usos distintos.

Ante una lectura fallida el gateway **retiene el último valor bueno** de esa
variable — nunca publica `0` ni `NaN` — y baja su bit en la máscara. La
validez se comunica siempre por el bloque de diagnóstico, nunca pisando el
dato.

## Endpoints HTTP

| Ruta | Qué da |
|---|---|
| `GET /` | Panel HTML en vivo, con una sección por equipo |
| `GET /cortes` | Pantalla de cortes de comunicación registrados |
| `GET /api/values` | JSON: valores, ciclo, epoch, estado, fallas y estadísticas del poller, por equipo |
| `GET /api/cortes` | JSON de los últimos 200 cortes registrados |
| `GET /api/salud` | JSON de salud por equipo, pensado para monitoreo externo |

`/api/salud` es el que vale la pena mirar de cerca: existe para que un chequeo
externo (una alarma, un monitor) no dependa de que el SCADA se entere por su
cuenta de que algo dejó de actualizarse. Por equipo devuelve:

```json
{
  "equipo": "AMB",
  "estado": 0,
  "datos_ok": true,
  "edad_dato_s": 1,
  "ciclo": 4821,
  "fallas": 0,
  "reconexiones": 0
}
```

`datos_ok` combina dos condiciones — que el equipo ya haya completado al menos
un ciclo **y** que ese ciclo haya sido `estado == 0` (OK) — así que es
`false` tanto para un equipo que está fallando ahora mismo como para uno que
**nunca respondió**. `edad_dato_s` distingue esos dos casos: vale `-1` como
centinela mientras no haya habido **ninguna lectura buena todavía** (de
ninguna variable), y a partir de la primera pasa a ser la antigüedad real del
último dato bueno en segundos.

Importante: `edad_dato_s` se mide contra el último ciclo que trajo **al
menos una lectura buena**, no contra el epoch del bloque de diagnóstico
Modbus (`+0..1`, el latido — ver más arriba). Son dos cosas a propósito
distintas: si se midiera contra el latido, un equipo caído mientras el
gateway sigue vivo y poleando publicaría una edad clavada cerca de cero para
siempre (el latido se sigue actualizando aunque las lecturas fallen todas),
justo lo contrario de lo que este endpoint existe para avisar. Con
`edad_dato_s` basado en la última lectura buena: un `-1` sostenido es la
señal de que el equipo jamás llegó a dar un dato bueno; una edad que crece
sin parar es la señal de un equipo que respondía y dejó de hacerlo.

## Por qué el gateway no escribe

El servidor Modbus está escrito a mano (no toma ninguna librería) y **no
implementa ninguna función de escritura**: ni FC05, ni FC06, ni FC15, ni FC16.
No es una etapa pendiente ni un olvido.

En una planta real hay coils cableados a comandos: apertura y cierre de
interruptores de media tensión, arranque y parada de motores, entre otros —
el equipo de ejemplo grande de este repo (`ejemplo-proteccion.yaml`) modela
justamente eso, con coils que representan el estado de un disyuntor. Un
gateway capaz de escribir es un gateway que puede propagar una escritura hasta
uno de esos coils. Con un servidor que no implementa ninguna función de
escritura, un tag mal configurado en el SCADA **no puede disparar un
interruptor por construcción** — no por disciplina del operador, ni por
revisión de código, sino porque el camino para hacerlo no existe en el
binario.

Toda petición de escritura que llegue se responde con la excepción Modbus 1
(función ilegal) y se deja registrada en el log como anomalía: que el SCADA
intente escribir es señal de que algo se configuró mal, y hay que enterarse.

## `equipos/` está fuera del control de versiones

Este repositorio es público. Las direcciones IP, los mapas de registros y los
nombres de los equipos de una red industrial real no son información para
publicar acá. Por eso `equipos/*.yaml` está en `.gitignore`, con una sola
excepción: los `equipos/ejemplo-*.yaml` que ya están en el repo (equipos
inventados, no equipos reales de ninguna instalación).

**Consecuencia que conviene decir en voz alta: la configuración real de tu
instalación no tiene respaldo en este repositorio.** Es una decisión
consciente, no un descuido — si se versionara, cualquiera con acceso al
repo público vería el mapa de tu red de campo. Quien despliegue este gateway
se hace cargo de respaldar sus propios `equipos/*.yaml` por su cuenta (backup,
repositorio privado propio, lo que corresponda en su organización).

Corré `make hooks` al clonar: instala un hook de pre-commit que corta el
commit si detecta una dirección IP privada (RFC 1918) en lo que se está por
subir — la forma más común en que el mapa de una red termina filtrado en un
ejemplo escrito con la IP que uno tenía a mano. En los ejemplos y tests de
este repo se usan direcciones del rango reservado para documentación (RFC
5737, `192.0.2.x`) en vez de una IP real.

## Migrar sin que el SCADA se entere

Guía general para introducir modbus-mapper donde ya hay un gateway
alimentando un SCADA en producción (la versión Python que este proyecto
reemplaza, u otro), sin que el SCADA note el cambio:

1. Correr el binario Go en la misma máquina o en una nueva, en un puerto
   Modbus **distinto** del que usa el gateway existente (por ejemplo `5021`
   si el actual ocupa `5020`), poleando los mismos equipos, con su propio
   puerto HTTP y su propia base SQLite. El gateway anterior sigue intacto,
   alimentando al SCADA sin cambios — es justo lo que ejercita el unit de
   systemd genérico de `deploy/`, que deja los puertos como flags explícitos.
2. Comparar en paralelo durante un tiempo razonable: valores publicados
   (`/api/values` de los dos), cortes detectados, microcortes contados,
   reconexiones. La condición para migrar es que coincidan (dentro del ruido
   esperable de que los dos polean en instantes ligeramente distintos).
3. Cuando coincidan, parar el proceso anterior y hacer que modbus-mapper tome
   el puerto que el SCADA ya está consultando, con el mismo `unit` y el mismo
   layout de registros (modo espejo, o modo compacto con la misma `base`). El
   SCADA no se entera: mismo protocolo, mismo mapa, mismo puerto — solo
   cambió el proceso del otro lado.
4. Cada equipo nuevo (que el gateway anterior no poleaba) se agrega recién
   después de que los equipos migrados estén estables, y conviene dejarlo
   poleando y registrando un tiempo antes de que el SCADA empiece a consumir
   sus tags.

El layout de direcciones publicado es, a todo esto, un contrato: agregar
variables a un equipo que ya está en producción tiene que crecer las
direcciones hacia adelante, nunca reordenar las existentes — mover una
dirección que un cliente SCADA ya tiene cargada hace que sus tags empiecen a
leer el valor de su vecino, en silencio y con valores perfectamente
plausibles.

## Testing

`go test ./...` corre los tres niveles: unitarios sin red (decodificación,
validación, agrupación en bloques, la máquina de estados de cortes con
secuencias sintéticas), de integración contra un servidor Modbus falso en el
mismo binario de tests (reconexión, cortes, watchdog), y los tests de carga de
los dos YAML de ejemplo. **Nunca se testea contra un equipo real** — un
barrido de direcciones puede dejar a un equipo de campo rechazando conexiones
por un buen rato, y eso no se arriesga ni en un test.

## Licencia

MIT — ver [`LICENSE`](LICENSE).
