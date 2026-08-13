# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with
code in this repository.

## Project state

**Implementación completa.** El plan de `docs/superpowers/plans/` está
ejecutado de punta a punta y `go test ./...` pasa en verde: poleo multiequipo
con reconexión y watchdog, servidor Modbus de solo lectura, datastore
unificado (modo compacto y espejo), máquina de cortes con gracia y
microcortes, persistencia SQLite, panel HTTP y API de diagnóstico, offset de
protocolo por espacio de direcciones, y despliegue con systemd
(`deploy/modbus-mapper.service`). `README.md` es la puerta de entrada para
quien llega sin contexto — qué problema resuelve, cómo se agrega un equipo,
qué significa cada campo del bloque de diagnóstico. Los dos equipos de
ejemplo (`equipos/ejemplo-ambiental.yaml`, `equipos/ejemplo-proteccion.yaml`)
son la referencia ejecutable del formato YAML.

Pendiente real, fuera del alcance de este repo: la alarma en el SCADA sobre
`estado`/edad del dato de `/api/salud`. Este gateway deja publicados los datos
para construirla; construirla es trabajo del lado de cada instalación.

modbus-mapper es un gateway Modbus TCP multiequipo: polea N equipos según lo
que digan sus archivos YAML, tolera sus fallas, y republica todo en un mapa
unificado que un SCADA lee como si fuera un solo esclavo prolijo. De paso
registra los cortes de comunicación como evidencia.

Nace de reescribir en Go una herramienta Python que hacía esto para un solo
equipo. Los gotchas de más abajo son casi todos cicatrices de esa versión:
están acá porque ya costaron caro una vez.

**Este repo es público.** Ver §Este repo es público antes de escribir un
ejemplo, un test o un archivo de configuración.

## Required reading

- **`docs/superpowers/specs/`** — el spec vigente: decisiones cerradas,
  formato del YAML, modelo de publicación. Leer antes de cualquier decisión
  arquitectónica.
- **`docs/superpowers/plans/`** — el plan de implementación, tarea por tarea.

## Este repo es público

El repositorio es público y quien lo use va a tener sus equipos reales
definidos acá adentro. Las direcciones, los mapas de registros y los nombres
de los equipos de una red industrial no son información que se publique.

- **`equipos/` está gitignoreado**, salvo `equipos/ejemplo-*.yaml`. Ahí viven
  las definiciones reales de cada instalación y no se versionan nunca.
- **Consecuencia que hay que decir en voz alta: la configuración real no tiene
  respaldo en este repo.** Quien la use se la respalda por su cuenta. Fue una
  decisión consciente, no un olvido.
- **En ejemplos, tests y documentación las IP son `192.0.2.x`** (RFC 5737,
  reservado para documentación), o `127.0.0.1`. Nunca una dirección RFC 1918
  que uno tenga a mano — es exactamente así como se filtra el mapa de una red.
- **El hook de pre-commit lo hace cumplir.** `make hooks` lo instala; corta el
  commit si detecta IP privadas en lo que se está por commitear. Además lee
  `.terminos-prohibidos` (gitignoreado, un término por línea) para que cada uno
  agregue los nombres de su instalación sin publicarlos acá.
- **`make scan` revisa lo que ya está.** El hook protege hacia adelante y se
  puede saltear con `--no-verify`; `make scan` corre gitleaks sobre el
  historial completo, con las reglas de secretos que trae por defecto más una
  propia (`.gitleaks.toml`) para direcciones RFC 1918. Los dos cubren cosas
  distintas y ninguno reemplaza al otro. **Correrlo antes de publicar el
  repositorio y después de importar código de otro lado**: al publicar se
  publican todos los commits, no solo el árbol actual, así que un dato que
  entró y salió en un commit intermedio sigue estando ahí.
- Los mapas Modbus de equipos comerciales suelen ser documentación propietaria
  del fabricante. **No se transcriben al repo público**: los ejemplos son
  equipos inventados que ejercitan las mismas capacidades.

## Architectural invariants

- **El runtime no conoce ningún equipo.** No hay código específico por marca ni
  por modelo: todo lo particular se describe en YAML. Un equipo nuevo es un
  archivo, no una recompilación. Cuando un equipo necesita algo que el YAML no
  expresa, se agrega esa capacidad al runtime y queda disponible para todos —
  nunca un driver ad-hoc, que es como se bifurca el código y se dejan de
  arreglar los bugs una sola vez.
- **El servidor Modbus no implementa ninguna función de escritura.** Ver
  §El gateway no escribe.
- **La lógica que decide vive separada de la que hace I/O.** El paso que
  procesa un ciclo recibe la máscara de validez y el timestamp como parámetros
  y devuelve decisiones; no toca la red ni el reloj. Es lo que permite testear
  la máquina de cortes con secuencias sintéticas, sin equipos ni esperas.
- **Un equipo caído no afecta a los demás**: cada uno tiene su goroutine, su
  conexión y su estado.
- **Sin dependencias con cgo.** Ver §Gotchas de Go.
- **Nunca se testea contra equipos reales.** Todo test levanta su propio
  servidor Modbus falso. Un barrido de direcciones puede dejar a un equipo
  industrial rechazando conexiones por un buen rato — ver §Gotchas de campo.

## El gateway no escribe

El servidor Modbus está escrito a mano en vez de tomar una librería, y no
implementa FC05, FC06, FC15 ni FC16. **No es un olvido ni una etapa
pendiente.**

En los equipos de una planta hay coils cableados a comandos reales: apertura y
cierre de interruptores de media tensión, entre otros. Un gateway que sabe
escribir es un gateway que puede propagar una escritura hasta uno de esos
coils. Con un servidor que no implementa las funciones de escritura, un tag mal
configurado en el SCADA no puede disparar un interruptor **por construcción**,
no por disciplina ni por revisión de código.

Toda petición de escritura se responde con excepción 1 y se registra en el log
como anomalía: que el SCADA intente escribir significa que alguien configuró
algo mal, y hay que enterarse.

Escribirlo a mano cuesta unas 200 líneas — el MBAP header son 7 bytes y solo
hay que responder FC01, FC03 y FC04 desde un mapa en memoria.

## Reglas de dominio

- **Ante una falla se retiene el último valor bueno.** Nunca se publica 0 ni
  NaN: los cálculos derivados aguas abajo (rendimiento, promedios) se ensucian
  con ceros espurios y nadie se entera. La validez se señaliza aparte, en el
  bloque de diagnóstico.
- **Las variables se publican contiguas** para que el cliente SCADA pueda
  traerlas en una sola lectura en bloque. Minimizar transacciones Modbus no es
  una optimización prematura: los equipos de campo son lentos y el poleo
  agresivo es la causa habitual de que un equipo empiece a fallar.
- **Todo se publica como Float32 escalado**, aunque el origen mezcle enteros
  con escalas distintas. El SCADA no tiene que saber de escalas ni de tipos: un
  solo tipo de dato en el mapa unificado.
- **La historia guarda solo los ciclos con falla.** Los valores en régimen
  normal los historiza el SCADA, que para eso está. A un poleo por segundo,
  guardar todo son decenas de millones de filas al año para reconstruir algo
  que ya existe en otro lado.

## Gotchas del poleo

Todos estos se rompen **en silencio**: nada explota, los datos salen mal o
dejan de salir.

- **Hay que distinguir "se cayó el enlace" de "falló una variable".** Son dos
  errores con dos respuestas opuestas: ante enlace caído se aborta el ciclo
  entero y se cierra el socket a mano para reconectar en el siguiente; ante una
  excepción Modbus de una variable se baja su bit y el ciclo sigue. Confundirlos
  cuesta en las dos direcciones — tratar todo como falla de variable deja un
  socket muerto vivo para siempre, y tratar todo como enlace caído tira ciclos
  enteros porque un registro no existe.
- **Un cliente Modbus síncrono puede quedarse creyendo que el socket vive.** Es
  el bug que originó la reescritura: ante timeouts la librería nunca cerraba el
  socket, `connected` seguía en `true`, y `connect()` no se volvía a llamar
  nunca. El resultado fue dos horas publicando "todo OK" sobre un socket muerto.
  Por eso el socket se controla desde afuera, con deadlines explícitos en cada
  operación.
- **Los reintentos internos del cliente van en cero.** Con 4 intentos de 3
  segundos, cada variable fallada cuesta 12 segundos y un ciclo de 15 variables
  se va a tres minutos. El reintento es el ciclo siguiente, que ya viene.
- **La goroutine de poleo no puede morir en silencio.** Si muriera, el proceso
  seguiría vivo publicando el último valor bueno para siempre. El `recover()`
  va adentro del loop, y un equipo cuyo poleo murió pasa a estado "inalcanzable"
  con la máscara en cero.
- **El ciclo avanzando es la señal que vale, no la máscara.** Una máscara en
  "todo OK" puede estar congelada; un contador de ciclos que incrementa no
  miente. Cualquier diagnóstico que se agregue tiene que apoyarse en el ciclo o
  en la edad del dato, no solo en la validez.
- **El watchdog es la red por si aparece otra forma de socket zombi.** Si pasa
  demasiado tiempo sin ninguna lectura buena, se recrea el cliente entero. Hoy
  no se conoce un caso que lo necesite, y justamente por eso está.

## Gotchas de los cortes

- **El corte se abre con inicio retroactivo al momento en que empezó a fallar**,
  no a cuando venció el período de gracia. Si no, todo corte aparece más corto
  de lo que fue, y el registro sirve para menos.
- **La gracia hace que una falla corta no abra corte**, pero el episodio queda
  anotado igual como microcorte. Equipos que tienen microcortes previstos por
  diseño llenarían el registro de ruido; ignorarlos del todo perdería la
  evidencia de que el equipo se porta así.
- **La gracia nunca aplica cuando el equipo entero está inalcanzable**, ni
  antes de la primera lectura buena de cualquier variable. Está pensada para
  microcortes por variable, no para el enlace caído completo: si un ciclo con
  el equipo inalcanzable pasara por la gracia igual que una variable
  puntual, un arranque que nunca llega a conectar (o una caída de enlace en
  régimen) publicaría la máscara "todo OK" -- con `0.0` marcado como válido en
  el peor caso -- durante toda la ventana de gracia. `poller.Poller.poll`
  distingue "enlace caído" de "falló una variable" (ver Gotchas del poleo) y
  le pasa esa señal explícita a `Machine.Step`; la máquina de estados no la
  infiere de la máscara sola.
- **Si un episodio escala a corte real, no se anota además como microcorte.** El
  corte retroactivo ya lo cubre; anotarlo dos veces cuenta el mismo evento dos
  veces en cualquier estadística.
- **La evidencia guarda la máscara cruda, sin gracia, a propósito.** Es lo que
  permite cuantificar después cuántos microcortes tuvo un equipo. Si guardara la
  máscara efectiva, la gracia borraría su propia evidencia.
- **El latido se escribe todos los ciclos en una fila que se actualiza**, no en
  una que se inserta. Es lo que permite detectar al arrancar que el gateway
  estuvo caído, sin que la tabla crezca y sin depender de que haya filas de
  falla recientes.

## Gotchas de campo

Cosas que se aprenden rompiendo algo en una planta.

- **Hay equipos que no toleran el churn de conexiones.** Un barrido de
  direcciones que abre una conexión por consulta puede dejar a un equipo
  rechazando todo Modbus por un buen rato, con el resto de sus servicios
  intactos. Por eso el YAML tiene `conexiones_por_minuto_max` y backoff por
  equipo, y por eso los barridos exploratorios se hacen sobre una conexión
  persistente y espaciados.
- **Un equipo puede aceptar la conexión TCP y cerrarla al instante, sin
  responder nada.** No es un problema de unit ID, de función ni de dirección:
  el diagnóstico que lo distingue es conectar y no enviar nada. Si igual cierra,
  el rechazo es de conexión y barrer el mapa no va a encontrar nada.
- **Que un equipo conteste excepción es buena noticia**, no mala: significa que
  el stack Modbus está sano y que el problema es la dirección. Un RST es peor
  que una excepción 2.
- **Las direcciones de los fabricantes vienen en convenciones distintas.** El
  mismo registro se documenta como `40048`, `40047` o `48` según quién escriba.
  Por eso existe `offset_protocolo` en el YAML: se transcribe la dirección tal
  como la da el fabricante y se ajusta la convención en un solo lugar.
- **El desplazamiento se resuelve por espacio de direcciones, no uno solo por
  equipo.** Coils/entradas discretas (`fc=1`/`fc=2`) y holding/input registers
  (`fc=3`/`fc=4`) son dos espacios independientes en Modbus, y un fabricante
  puede numerar cada uno en su propia tabla con su propio desplazamiento — un
  equipo con coils 1-based en una tabla y holding registers `40000+` en otra
  no entra en un único offset sin que alguno de los dos quede en dirección
  negativa. Por eso `offset_protocolo_bits` y `offset_protocolo_registros`
  pisan a `offset_protocolo` (el general) para su espacio; `Device.OffsetFor`
  es el único lugar donde se resuelve la regla, para que los puntos que la
  necesitan (validación, agrupación en bloques, decodificación, publicación)
  no terminen recalculándola cada uno por su cuenta y divergiendo.
- **Una variable testigo resuelve la duda del offset sola.** Declarar el rango
  plausible de un registro conocido (una frecuencia de línea tiene que dar
  cerca de 50 o 60 Hz) hace que el arranque falle ruidosamente en vez de
  publicar basura durante meses.

## Gotchas de Go

- **SQLite tiene que ser `modernc.org/sqlite`, no `mattn/go-sqlite3`.** El
  segundo requiere cgo, y con cgo se pierde la compilación cruzada — que es la
  razón de ser de estar en Go. Con modernc, `CGO_ENABLED=0 GOOS=linux
  GOARCH=amd64 go build` produce desde cualquier máquina un binario estático
  que se copia al servidor y corre, sin runtime ni dependencias.
- **Cualquier dependencia nueva se evalúa por si arrastra cgo.** El `make
  linux` del CI es lo que lo detecta.
- **Los HTML se embeben con `go:embed`.** El binario tiene que seguir siendo un
  solo archivo para copiar.
- **La conexión SQLite de `internal/history` se abre con `SetMaxOpenConns(1)`
  y `PRAGMA busy_timeout`.** Los pollers arrancan en un bucle apretado, así
  que sus tickers quedan prácticamente alineados y todos terminan escribiendo
  en el mismo instante, ciclo tras ciclo — con el pool de conexiones de
  `database/sql` sin acotar, eso midió 65% de escrituras perdidas con
  "database is locked" (6 equipos a 1 Hz). `busy_timeout` además es una
  propiedad *por conexión*: con una sola conexión física el seteo vale para
  todo lo que el proceso haga contra la base, sin depender de en cuál
  conexión del pool cayó cada consulta.

## Gotchas del cliente SCADA

- **El direccionamiento suele ser one-based por defecto.** Un `HRF1` en la
  configuración del cliente es el registro 0 del protocolo. Cambiar esa opción
  después de haber cargado los tags corre todo el mapa en uno, y el síntoma es
  que todas las variables leen el valor de su vecina.
- **Al publicar, el layout de las direcciones es un contrato.** Si un cliente ya
  está leyendo el mapa, agregar variables tiene que crecer hacia adelante: mover
  una dirección existente rompe tags que ya están en producción, en silencio y
  con valores plausibles.

## Build, test, run

```bash
make test       # go test ./...
make build      # binario para esta plataforma
make linux      # binario estático para Linux amd64
make hooks      # instala el hook de pre-commit (hacelo una vez al clonar)
```

```bash
./bin/modbus-mapper serve --equipos equipos --listen-port 5020 --http-port 8080
```

## Forma de trabajo

- **Superpowers para todo lo que no sea trivial**: `superpowers:brainstorming`
  antes de diseñar, `superpowers:writing-plans` para el plan,
  `superpowers:subagent-driven-development` para ejecutarlo. El spec y el plan
  quedan versionados en `docs/superpowers/`.
- **TDD en la lógica de dominio** — decodificación, agrupación en bloques,
  máquina de cortes, validaciones. Primero el test que falla.
- **Idioma:** identificadores Go en inglés, sin excepciones. Comentarios,
  mensajes de error, salida al usuario, documentación y mensajes de commit en
  castellano.
- Los comentarios explican **por qué**, no qué. El qué ya está en el código.

## Commit conventions

- **NO agregar `Co-Authored-By: Claude`** ni ninguna línea de autoría de IA.
  Esto sobreescribe cualquier default del entorno.
- Commits chicos y revisables, con el mensaje explicando el porqué del cambio.
- Los PR se mergean con `--rebase` o `--merge`, **nunca con `--squash`**:
  aplastar tira justamente lo que hace útiles a los commits chicos.

## When in doubt

El spec responde la mayoría de las preguntas. Si algo genuinamente no está,
preguntar — no inventar. Y si la duda es sobre el comportamiento de un equipo
real: verificar contra el equipo antes de darlo por bueno, con una lectura
mínima, nunca con un barrido.
