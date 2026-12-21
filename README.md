# vmforge

![license](https://img.shields.io/badge/license-MIT-blue) ![go](https://img.shields.io/badge/go-1.27-00ADD8) ![platform](https://img.shields.io/badge/platform-QEMU%2FKVM-orange) ![status](https://img.shields.io/badge/system-verified%20in%20real%20VMs-brightgreen)

**De una descripción en lenguaje natural a una imagen Linux verificada en una VM real.**

El LLM rellena una **VMSpec tipada**; vmforge aplica políticas, construye la imagen con QEMU/KVM, comprueba el resultado por SSH y entrega un **manifest auditable**. El modelo no ejecuta comandos en el host ni puede introducir scripts libres en la especificación.

> **In English.** vmforge turns a natural-language request into Linux VM images (or multi-VM topologies) built with QEMU/KVM and **verified in real VMs**, with an auditable manifest. The LLM never executes anything: it only picks and parameterizes roles from a curated catalog, and a fixed fail-closed interpreter does the work. It is both a working tool (Go, 14 packages, 300+ tests, real-VM smoke tests) and a research project asking whether that restriction beats free-form scripts under the same verification harness; the experimental design (3-arm ablation, hypotheses H1–H6) is defined; running the full evaluation is the next stage and no results are claimed. Docs are in Spanish.

Este repositorio es **a la vez un sistema de software y un proyecto de investigación**: el código implementa el método y la documentación define cómo se evalúa si el método es mejor que la alternativa.

## Proyecto de investigación

> **¿Puede un LLM, restringido a elegir y parametrizar roles de un catálogo curado, generar infraestructura verificable con una tasa de éxito y un costo mejores que generar scripts libres bajo el mismo arnés de verificación?**

Para que la respuesta sea atribuible al catálogo (y no solo a verificar y reintentar), la evaluación compara **tres brazos**:

| Brazo | Catálogo | Verificación en VMs reales + reintentos |
|---|---|---|
| **B0 — Base**: un script del LLM | no | no |
| **B1 — Base + bucle**: scripts libres con el mismo feedback y máx. 3 intentos | no | sí |
| **B2 — vmforge** | sí | sí |

| Hipótesis | Enunciado (resumen) |
|---|---|
| **H1** (principal) | En topologías multi-VM, B2 tiene mayor éxito total que B1 |
| H2 | En una VM, B2 no es peor que B1 |
| H3 | Verificar y reintentar mejora el éxito (B1 > B0) |
| H4 | El costo por imagen verificada de B2 no supera al de B1 |
| H5 | B2 responde `unsupported` ante lo que está fuera del catálogo |
| H6 | B1 viola más la política de seguridad que B2 |

Definiciones, criterios de refutación y plan de análisis: [docs/hipotesis.md](docs/hipotesis.md). Alcance, fases y criterio de cierre: [docs/alcance.md](docs/alcance.md).

### Alcance de esta entrega

| Parte | Situación |
|---|---|
| Sistema: v1 (una VM) y v2 (topologías, 6 roles) | **incluido y verificado con VMs reales** |
| Diseño experimental: pregunta, 3 brazos, hipótesis H1–H6, plan de análisis y preregistro (ADR-0034, 0035) | **incluido** |
| `spec` y `build` con un LLM real | **validados** (2026-12-20); el primer `build` destapó un defecto real, corregido en el ADR-0036 |
| Ejecución de la evaluación completa (40 prompts × 3 brazos × 3 repeticiones) | **siguiente etapa**, fuera de esta entrega |
| Resultados y veredicto de H1–H6 | **no se afirma ninguno**: la evaluación no se ejecutó |

Lo demostrado en esta entrega es que el método **funciona** (imágenes y topologías verificadas, defectos reales encontrados y corregidos). Que sea **mejor** que la alternativa es la pregunta que el diseño experimental deja formulada para la siguiente etapa.

## Ejemplo de ejecución real

Salidas copiadas de una terminal (modelo `deepseek-v4.1-flash-1214-economy`, KVM, 2026-12-20):

```text
$ ./vmforge spec "Servidor Ubuntu con Nginx y un usuario deploy, firewall que permita solo 22 y 80"
tokens: 2078 in, 484 out, 0 cache; cost: $0.000482
{ "name": "web-nginx-deploy", "base": "ubuntu-24.04", ... "firewall": {"default": "deny", "allow": [22/tcp, 80/tcp]} }

$ ./vmforge build "Servidor Ubuntu con Nginx y un usuario deploy, firewall que permita solo 22 y 80"
image: web-deploy.qcow2
manifest: web-deploy.qcow2.manifest.json
verified: true
tokens: 2078 in, 456 out, 2048 cache; cost: $0.000227
checks: 16 passed, 0 failed
as-built: 16 passed, 0 failed
```

`verified: true` significa que pasaron los checks en la VM viva **y** en la imagen tal como se entrega. El primer intento de este mismo comando falló (`user.deploy.sudo`) y reveló un defecto real del sistema, corregido en el [ADR-0036](docs/decisions/0036-sudo-implica-grupo-sudo.md).

## Mapa del repositorio

| Ruta | Contenido |
|---|---|
| `cmd/`, `internal/` | Código Go del sistema (CLI, catálogo, topologías, verificación, planner, evaluación) |
| `examples/` | Specs y topologías de ejemplo ejecutables |
| `prompts/` | Suite de evaluación (30 prompts de una VM con su spec de referencia) |
| `docs/` | Documentación; empezá por [docs/README.md](docs/README.md) |
| `docs/decisions/` | 37 decisiones de arquitectura y de investigación (ADR) |
| `docs/resultados/` | Reservado para los datos de la evaluación y sus reglas |
| `odd/` | Bitácora de desarrollo (tareas y decisiones); ver [odd/README.md](odd/README.md) |
| `CITATION.cff` | Cómo citar este trabajo |

## El sistema

vmforge construye sobre **Ubuntu 24.04 (x86_64)** dos tipos de resultado:

- **Una VM** (v1): una imagen `.qcow2` independiente y un `<imagen>.manifest.json` con la spec, hashes, versiones de paquetes, checks y tiempos.
- **Una topología multi-VM** (v2): varias VMs en redes aisladas, compuestas con **roles de un catálogo curado** (`nginx-tls`, `docker-host`, `prometheus`, `node-exporter`, `k3s-server`, `k3s-agent`). Cada nodo produce su imagen y un `manifest.json` v2 describe la topología completa.

En ambos casos `verified` exige que pasen los checks de la VM viva **y** los de la imagen tal como se entrega (arranque *as-built*). Guía para probarlo: [docs/guia-de-pruebas.md](docs/guia-de-pruebas.md).

## Cómo empezar

```bash
git clone https://github.com/whoisaliaga/vmforge.git
cd vmforge
go build ./cmd/vmforge

# Validación local: no usa LLM ni arranca una VM.
./vmforge validate examples/smoke.yaml

# Validación de una topología multi-VM (catálogo, expansión, enlaces y presupuesto del host).
./vmforge validate examples/lab-exporters.yaml
./vmforge validate examples/web-docker-tls.yaml

# Generación, build y verificación a partir de un prompt.
export LLM_API_KEY="..."
./vmforge build "Servidor Ubuntu con Nginx, Docker, usuario deploy con SSH solo por llave y firewall que solo permita 22 y 443"
```

Para construir sin llamar al LLM, usando la spec mínima del smoke:

```bash
./vmforge build --from examples/smoke.yaml

# Topología multi-VM sin LLM: escribe <salida>/<topología>/<nodo>.qcow2 y manifest.json.
./vmforge build --from examples/lab-exporters.yaml
```

Las imágenes y manifests se escriben por defecto en el directorio actual. En v1 la salida es `<imagen>.qcow2` + `<imagen>.qcow2.manifest.json`; en topologías es un directorio `<salida>/<topología>/` con una imagen por nodo y `manifest.json` (ver «Topologías multi-VM»).

## Requisitos

- **Go 1.27 o superior**.
- **QEMU**: `qemu-system-x86_64` y `qemu-img` disponibles en `PATH`.
- **KVM recomendado**: acceso de lectura/escritura a `/dev/kvm`. Si no está disponible, vmforge avisa y usa emulación de QEMU (TCG), considerablemente más lenta.
- **Red** para la primera descarga de la imagen cloud y para instalar los paquetes declarados desde los repositorios de Ubuntu. La base queda en caché y su SHA-256 se vuelve a comprobar antes de cada uso.
- **`LLM_API_KEY`** para los comandos que generan contenido con el LLM: `build "<prompt>"`, `spec` y `eval`. No se necesita para `build --from`, `validate`, `verify` ni `manifest`.
- **Disco y memoria**: una imagen ocupa ~2 GB reales (10 GB virtuales) y un laboratorio de 3 nodos ~6 GB; el pico de RAM medido más alto fue ≈ 4 GB (k3s con 3 VMs). Usá `TMPDIR` y `VMFORGE_CACHE_DIR` en un disco real: `/tmp` suele ser RAM y se vacía al reiniciar.
- **Modelo configurable**: `--model` tiene prioridad sobre `VMFORGE_MODEL`; si ambos están ausentes se usa `deepseek-v4.1-flash-1214-economy`.
- **Endpoint OpenAI-compatible**: se usa `https://api.llmapi.ai/v1` por defecto. `LLM_BASE_URL` permite seleccionar otra raíz compatible; vmforge añade `/chat/completions`. Esta variable también permite apuntar los tests a un servidor `httptest`, sin red externa.

La única base soportada en v1 está pineada por URL y checksum:

```text
https://cloud-images.ubuntu.com/noble/20261215/noble-server-cloudimg-amd64.img
SHA-256: 8b30889c4dd7210ebb9a875fb57ea0a678064afcbeea2c73fc921352dacf8757
```

El CLI guarda la base en el directorio de caché del usuario (`os.UserCacheDir()/vmforge`, normalmente `~/.cache/vmforge` en Linux). Si definís `VMFORGE_CACHE_DIR`, el CLI usa ese directorio (debe contener `ubuntu-24.04.img`, o se descarga ahí) y también lo respeta el test smoke descrito más abajo.

## Arquitectura

```mermaid
flowchart TD
    P[Prompt] --> L[internal/llm\nchat completions + function calling]
    Y[YAML existente] --> S[internal/spec + internal/policy\nvalidación y políticas]
    L --> S
    S --> R[internal/render\ncloud-init declarativo]
    R --> B[internal/build\nbase pineada + overlay + seed ISO]
    B --> Q[internal/runner\nQEMU/KVM headless]
    Q --> V[internal/verify\nchecks por SSH y red]
    V -->|fallos estructurados; máximo 3 intentos totales| L
    V -->|todos los checks pasan| M[internal/manifest]
    M --> O[imagen qcow2 + manifest.json]
```

`internal/pipeline` coordina este recorrido. En el camino con prompt, los fallos vuelven al planificador con `expected` y `observed`; hay validación seca antes de cada build y no se reconstruye una spec repetida. `build --from` sigue el camino offline, sin bucle de LLM.

### Un prompt → spec, topología o `unsupported`

Un prompt se planifica con function calling y **tres herramientas** excluyentes:

- `submit_vm_spec`: un servidor Ubuntu 24.04 ordinario descrito por paquetes, servicios, usuarios y firewall (formato v1 de VMSpec).
- `submit_topology`: una topología multi-VM cuyos roles salen **solo** del catálogo curado; el esquema de la herramienta incluye un enum con los nombres de rol del catálogo y los parámetros se validan después contra la receta.
- `report_unsupported`: cuando el catálogo y una spec de una VM no pueden satisfacer el pedido, el LLM responde con un motivo y los roles más cercanos. Es una respuesta honesta, no un fallo de build: no se reintenta, no se arranca ninguna VM y no se inventa un rol, una fuente ni un comando. La CLI la imprime como `unsupported: <motivo>` y `closest roles: ...` por stderr y sale con código 1.

El mensaje de sistema contiene instrucciones fijas seguidas de `catalog.Summary()` como **prefijo estable** (el mismo texto byte a byte entre llamadas para el mismo catálogo), de modo que el proveedor pueda cachearlo; el prompt del usuario y el feedback de corrección van después, en mensajes posteriores. Si el modelo no devuelve una llamada a herramienta, se acepta como respaldo un JSON en `message.content`: un objeto con `nodes` se interpreta como topología y uno con `base`/`resources` como spec; cualquier otra cosa es un error, sin adivinar.

El bucle de planificación hace **como máximo 3 intentos totales** (ADR-0018), tanto para specs como para topologías. Cada intento cuenta aunque no arranque ninguna VM:

- Una spec pasa primero por validación seca (esquema, políticas y presupuesto); una topología pasa por `topology.Validate` + `Expand` + la compuerta de presupuesto del host (`policy.CheckTopology`). Los errores de rol desconocido, parámetros, enlaces o presupuesto vuelven al LLM como feedback estructurado **sin bootear**.
- Si la validación seca pasa, se construye y verifica; los checks fallidos vuelven con `id`, `expected`, `observed` (y `node` en topologías).
- Repetir un plan idéntico al último que falló corta el bucle sin reconstruir.
- El manifest registra `prompt`, `model`, `retries = intentos - 1`, `usage` y `cost_usd` igual que en v1.

El catálogo curado embebido incluye estos roles T1:

| Rol | Paquetes | Puertos | Qué hace |
| --- | --- | --- | --- |
| `node-exporter` | — | `9100/tcp` | Exportador de métricas de Prometheus; `provides: metrics-endpoint`. |
| `prometheus` | — | `9090/tcp` (`web`) | Servidor Prometheus pinneado (v3.17.0, sha256 verificado) que scrapea cada `ip:puerto` de los nodos que proveen `metrics-endpoint` cada 15 s (`job_name: vmforge`), con `/-/ready` como check; `requires: metrics-endpoint` y `provides: prometheus-ui`. |
| `nginx-tls` | `nginx` | `443/tcp` (`https`) | Nginx con certificado autofirmado (`cn`, por defecto `localhost`), respuesta 200 sobre TLS y **sin** escuchar en el puerto 80; `provides: web-https`. |
| `docker-host` | `docker.io` | — | Motor Docker habilitado (`docker.service`). |
| `k3s-server` | — | `6443/tcp` (`api`), `10250/tcp` (`kubelet`), `8472/udp` (`flannel`) | Servidor/control-plane de Kubernetes ligero k3s (v1.37.4+k3s1, binario pinneado y sha256 verificado) con `cluster_token` generado al construir en `/etc/rancher/k3s/config.yaml` (modo 0600), `node-ip` y `tls-san` desde la IP del nodo, `write-kubeconfig-mode: "0600"`, Traefik y ServiceLB deshabilitados; `provides: k3s-api` vía `api`; check HTTPS `/healthz` con el 401 anónimo medido. |
| `k3s-agent` | — | `10250/tcp` (`kubelet`), `8472/udp` (`flannel`) | Agente k3s (`requires: k3s-api`) que configura `server: https://<ip-del-primer-proveedor>:6443` con el mismo secreto `cluster_token` (config en modo 0600), sin exponer el puerto 6443; check `k3s-agent.service` activo. |

Pedidos fuera de estos roles (bases de datos, clústeres, SDN, etc.) siguen respondiendo correctamente `unsupported` con los roles más cercanos hasta que se agreguen más roles T1.

### Mapa de paquetes

| Paquete | Responsabilidad |
| --- | --- |
| `cmd/vmforge` | CLI con Cobra, argumentos, flags y presentación de resultados. |
| `internal/spec` | Tipos de VMSpec, parseo YAML/JSON estricto y validación semántica. |
| `internal/policy` | Límites de recursos, firewall deny-by-default y allowlist opcional de paquetes. |
| `internal/render` | VMSpec y roles → `user-data`, `meta-data`, `network-config` de cloud-init y el intérprete fijo `vmforge-actions` (embebido). |
| `internal/build` | Descarga y checksum de la base, overlay qcow2 y seed ISO9660 `CIDATA`. |
| `internal/runner` | QEMU/KVM o TCG, port-forwards, readiness de cloud-init y cliente SSH. |
| `internal/verify` | Derivación y ejecución de checks de paquetes, usuarios, servicios, puertos, firewall, SSH y red. |
| `internal/manifest` | Persistencia y carga del reporte de auditoría, hashes y resultados. |
| `internal/pipeline` | Orquestación de build, verificación offline, topologías y claves efímeras. |
| `internal/catalog` | Catálogo curado de roles embebido (paquetes, acciones tipadas, puertos, checks). |
| `internal/topology` | Parseo/validación de topologías, expansión de `count` con IPs/MACs deterministas, enlaces `provides`/`requires` y olas de arranque. |
| `internal/network` | Conmutador L2 en userspace sobre loopback para las redes aisladas de topología. |
| `internal/llm` | Interfaces `SpecGenerator`/`ScriptGenerator`/`Planner`, cliente HTTP OpenAI-compatible, function calling (`submit_vm_spec`, `submit_topology`, `report_unsupported`), prefijo estable del catálogo, uso y precios. |
| `internal/eval` | Suite de prompts, brazos vmforge/baseline y métricas comparativas. |

## Referencia de la CLI

Tras `go build ./cmd/vmforge`, los comandos se ejecutan como `./vmforge` desde la raíz del repositorio (o como `vmforge` si el binario está en `PATH`).

```bash
# Prompt → spec, topología o unsupported → build real → checks → imagen/manifest o directorio de topología.
./vmforge build "Servidor Ubuntu con Nginx y usuario deploy"
./vmforge build --model deepseek-v4.1-flash-1214-economy "Servidor Ubuntu con Nginx"
./vmforge build "Dos exporters de Prometheus en una red aislada"

# Spec existente → build y verificación, sin LLM.
./vmforge build --from examples/smoke.yaml

# Prompt → plan único sin construir ni arrancar VMs. Imprime JSON por stdout:
# VMSpec si es un servidor, o Topology si es multi-nodo; los errores de
# validación seca y el uso de tokens van por stderr. Unsupported sale con 1.
./vmforge spec "Servidor Ubuntu con Nginx"
./vmforge spec --model deepseek-v4.1-flash-1214-economy "Dos exporters en red aislada"

# Esquema + validación semántica + políticas; imprime OK si pasa.
./vmforge validate examples/web-deploy.yaml

# Reejecuta los checks usando <imagen>.manifest.json, sin LLM.
./vmforge verify smoke.qcow2

# Reejecuta offline una topología completa desde su directorio (manifest v2 + imágenes).
./vmforge verify lab-exporters/

# Imprime el manifest JSON asociado a la imagen v1.
./vmforge manifest smoke.qcow2

# Resume el manifest v2 de una topología (nodos, hashes, roles, redes, tiempos y checks).
./vmforge manifest lab-exporters/

# Ejecuta los dos brazos de evaluación y muestra la tabla comparativa.
./vmforge eval --suite prompts/
./vmforge eval --suite prompts/ --model deepseek-v4.1-flash-1214-economy
```

Flags disponibles:

| Comando | Flags |
| --- | --- |
| `build` | `--from <archivo>` selecciona una spec o topología existente sin LLM; `--model <modelo>` selecciona el LLM para la forma con prompt (spec, topología o unsupported). |
| `spec` | `--model <modelo>`; planifica una sola vez y no construye. La topología se imprime como JSON indentado (JSON también es YAML válido). |
| `eval` | `--suite <directorio>` (obligatorio) y `--model <modelo>` para ambos brazos. |
| `validate`, `verify`, `manifest` | Sin flags propios; detectan v1 (spec/imagen) o topología por el archivo o directorio. |

`verify` observa la imagen tal como se entregó (arranca un overlay nuevo con un seed de solo acceso: no reinstala paquetes ni vuelve a aplicar el firewall) y exige que el manifest esté junto a la imagen con el nombre `<imagen>.manifest.json`; si recibe un directorio, usa el `manifest.json` v2 de la topología. `manifest` imprime el JSON del manifest v1 y un resumen legible del manifest v2, incluido el veredicto as-built cuando está presente. `eval` ejecuta la suite de 30 prompts con la API de llmapi y VMs reales; no es un test unitario ni una demo offline. La ayuda completa está en `./vmforge --help` y `./vmforge <comando> --help`.

`build` termina con un **arranque as-built** de la imagen final ya aplanada: la arranca con un overlay nuevo y un seed de solo acceso (sin reinstalar paquetes ni re-aplicar el firewall), espera readiness con el marcador de acciones y repite los checks. El veredicto `verified` es `true` solo si pasan **ambos**: los checks de la VM viva durante el build y los checks de la imagen tal como se entrega. Los fallos de checks as-built se imprimen como `failed as-built: <id>` con `expected`/`observed`, junto con la línea `as-built: N passed, M failed`. El costo es **un arranque extra por VM** (del orden de 25 s con KVM). El manifest v1 registra los campos opcionales `as_built_checks`, `as_built_verified` y el tiempo `as_built`; los manifests antiguos sin esos campos siguen cargando y funcionando.

### Topologías multi-VM (v2)

Una topología declara redes aisladas y nodos que usan roles del catálogo curado. Cada nodo se expande con IPs estáticas y MACs deterministas; `count` replica un nodo como `<nombre>-1`, `<nombre>-2`, etc. El ejemplo completo [`examples/lab-exporters.yaml`](examples/lab-exporters.yaml) despliega dos `node-exporter` en la red `lab`. El ejemplo [`examples/web-docker-tls.yaml`](examples/web-docker-tls.yaml) reproduce el pedido original del usuario («Servidor Ubuntu con Nginx, Docker, usuario deploy con SSH solo por llave y firewall que solo permita 22 y 443») y ahora **pasa** la verificación viva y as-built: un nodo `web` con los roles `nginx-tls` y `docker-host`, HTTPS autofirmado en 443, Docker activo y firewall que solo permite 22 y 443 (nada escucha en 80). El ejemplo [`examples/lab-monitoring.yaml`](examples/lab-monitoring.yaml) despliega dos `node-exporter` y un nodo `prometheus` en la red `lab`: el rol `prometheus` (`requires: metrics-endpoint`) genera su `prometheus.yml` con los `ip:9100` de los dos exportadores y el verificador añade los checks `reach.prometheus->exporter-1:tcp/9100` y `reach.prometheus->exporter-2:tcp/9100`. El ejemplo [`examples/lab-k3s.yaml`](examples/lab-k3s.yaml) despliega un nodo `server` (`k3s-server`, 2 CPU y 2048 MB) y dos agentes `agent-1`/`agent-2` (`k3s-agent`, 1 CPU y 1024 MB) en la red `lab`: los agentes (`requires: k3s-api`) generan su configuración en modo 0600 con la IP del servidor y el mismo `cluster_token`, y el verificador añade `reach.agent-1->server:tcp/6443` y `reach.agent-2->server:tcp/6443`. Limitación honesta: el arnés sin privilegios no ejecuta `kubectl` (ADR-0012), así que ningún check asevera la pertenencia del agente al clúster; la prueba son `k3s-agent.service` activo, los listeners de kubelet/flannel en cada agente, los `reach` al API del servidor y el `/healthz` HTTPS del servidor (401 anónimo medido). Configuración de ejemplo:

```yaml
name: lab-exporters
networks:
  - name: lab
    kind: isolated
    cidr: 10.10.0.0/24
nodes:
  - name: exporter
    role: node-exporter
    count: 2
    resources: { cpus: 1, memory_mb: 1024, disk_gb: 5 }
    networks: [lab]
```

- `provides: [{name, via}]`: un rol declara qué capacidad ofrece y por qué puerto expuesto (`via` referencia un `expose.name` del mismo rol).
- `requires: [capacidad]`: otro rol declara qué capacidad necesita; la topología exige que compartan red y el verificador deriva un check TCP `reach` desde el consumidor hacia la IP del proveedor.

Comportamiento por comando para topologías:

- `validate <topologia.yaml>`: parseo estricto, validación contra el catálogo embebido, expansión, derivación de enlaces y compuerta de presupuesto del host (`policy.ReadHost` + `CheckTopology`) sin arrancar ninguna VM. Imprime `OK` y una línea resumen (`topology`, nodos, redes, CPUs y MB totales) o los errores estructurados por stderr con salida 1.
- `build --from <topologia.yaml>`: valida, arranca todos los nodos por olas, verifica los checks v1 prefijados por nodo, los checks de rol y los `reach` entre nodos, aplana cada nodo, ejecuta la verificación **as-built** offline sobre las imágenes aplanadas y escribe el manifest `version: 2`. `verified` es `true` solo si pasan los checks de la VM viva y los as-built. Imprime el directorio de la topología, el manifest, `verified`, la ruta de imagen de cada nodo, el número de checks, cada check fallido con `expected`/`observed` y, aparte, `as-built: N passed, M failed` con cada check as-built fallido; sale con 0 solo si `verified` es true. Los errores van a stderr.
- `verify <directorio>`: re-verificación offline desde las imágenes guardadas. Comprueba primero el SHA-256 de cada imagen contra el manifest (si no coincide, falla nombrando el nodo sin arrancar QEMU), re-expande la topología con el catálogo embebido y falla con `catalog changed` si cambió la versión de un rol o una fuente pinneada, y luego arranca overlays nuevos con semillas **access-only**: se conservan hostname, usuarios, clave de build nueva, `network-config` con las mismas MAC/IP y el intérprete, pero no se reinstalan paquetes, no se reescriben archivos de rol y `actions.json` queda vacío (el intérprete aún escribe `actions.ok`). Así se observa la imagen tal como se construyó, sin re-descargar artefactos ni enmascarar drift; el firewall persiste en la imagen. No escribe nada dentro del directorio de la topología.
- `manifest <directorio>`: imprime un resumen legible con nombre, nodos e `image_sha256`, roles, redes, `verified`, tiempos y recuento de checks. Para imágenes v1 mantiene el JSON.

Layout de salida de una topología:

```text
<salida>/<topología>/
  <nodo>.qcow2        # una imagen independiente por nodo expandido
  manifest.json       # version: 2 (topología, expansión, enlaces, catálogo, checks, tiempos)
```

Las imágenes de topología son qcow2 **sin comprimir**, igual que v1. La compresión `zstd` (`CompressImages`) está apagada por defecto y solo se activa por la API de `pipeline.TopologyOptions` cuando la salida vive en un disco chico o en RAM; `verify` offline funciona con imágenes planas o comprimidas con zstd.

### Tokens y costo

`spec` imprime su JSON por stdout y un resumen de tokens y USD por stderr (también cuando el plan es `unsupported`). Los builds con prompt incluyen el mismo resumen, tanto si el plan es una spec como una topología; y `eval` muestra tokens de entrada, salida y caché, costo por brazo y total. El manifest registra `usage` (`tokens_in`, `tokens_out`, `cache_tokens`) y `cost_usd` cuando el modelo tiene precio conocido.

Para `deepseek-v4.1-flash-1214-economy`, la tabla vigente en USD por millón de tokens es: entrada **0.12**, salida **0.48** y caché **0.002**. Los tokens cacheados incluidos en `prompt_tokens` se cobran solo a la tarifa de caché, no dos veces como entrada. Para un modelo sin precio configurado se muestran los tokens y se omite el costo en vez de estimarlo con datos inventados.

## Ejemplos de VMSpec

- [`examples/web-deploy.yaml`](examples/web-deploy.yaml) reproduce el ejemplo S4: Nginx, Docker, usuario `deploy` sin sudo, DHCP y firewall con `22/tcp` y `443/tcp` permitidos.
- [`examples/smoke.yaml`](examples/smoke.yaml) es la spec mínima usada para la demo real: un usuario, sin paquetes ni servicios extra, DHCP y solo `22/tcp` permitido.

```yaml
name: smoke
base: ubuntu-24.04
resources: { cpus: 1, memory_mb: 1024, disk_gb: 5 }
packages: []
users:
  - name: deploy
    ssh_keys: []
    sudo: false
services: []
firewall:
  default: deny
  allow: [{ port: 22, proto: tcp }]
network:
  interfaces: [{ name: eth0, mode: dhcp }]
```

`users` no puede estar vacío. `ssh_keys` puede omitirse o quedar vacío: vmforge inyecta una clave pública de build efímera para poder verificar la VM; la privada permanece en un temporal del host y se elimina al terminar. Para claves propias, hay que usar claves públicas SSH válidas, no placeholders.

La validación y la verificación son distintas: una spec puede ser válida y aun así fallar en la VM. En particular, cada entrada de `firewall.allow` exige un listener no-loopback alcanzable; `web-deploy.yaml` documenta S4, pero no configura un servicio TLS en `443`. Para una demo mínima verificable se usa `smoke.yaml`.

## Cómo funciona la verificación

1. La **VMSpec tipada** pasa esquema, validación semántica y políticas antes de construir.
2. Cada campo deriva **checks observables** de paquetes, usuarios, servicios, red, puertos, firewall y SSH.
3. vmforge arranca una **VM real**, espera el centinela `boot-finished` (y el marcador de acciones), entra por **SSH** con una clave efímera y evalúa los checks de la VM viva.
4. Aplana la imagen entregada y la arranca **tal como salió** con un overlay nuevo, una clave e instance-id frescos y un seed de solo acceso; repite los checks sin reinstalar nada.
5. Cada check registra `expected`, `observed` y `passed`; la imagen está verificada solo si pasan **todos** los checks en la VM viva **y** en la imagen aplanada as-built. En topologías, `verified` exige lo mismo para todos los nodos y los `reach` entre nodos.
6. El **manifest** conserva spec, baseline, hashes, versiones, checks vivos (`checks`), checks as-built (`as_built_checks`), el veredicto `as_built_verified` y el tiempo `as_built`; `verify` los reejecuta sin LLM.

El contrato completo, incluida la allowlist base y la semántica de puertos, está en [`docs/verification.md`](docs/verification.md).

## Tests y smoke

```bash
# Suite rápida: unitarios, golden files y mocks; no requiere KVM ni API.
go test ./...

# Test de integración real: descarga/reutiliza la base y arranca QEMU.
VMFORGE_SMOKE=1 VMFORGE_CACHE_DIR="$HOME/.cache/vmforge" go test ./internal/pipeline -run Smoke -v

# Smokes reales de red y de topología multi-VM (incluyen verify offline).
VMFORGE_SMOKE_NET=1 VMFORGE_CACHE_DIR="$HOME/.cache/vmforge" go test ./internal/pipeline -run SmokeNet -v
VMFORGE_SMOKE_TOPOLOGY=1 VMFORGE_CACHE_DIR="$HOME/.cache/vmforge" go test ./internal/pipeline -run SmokeTopology -v

# Smoke real del planificador sin LLM: rol desconocido (rechazo seco rápido, sin QEMU) → topología real y verify offline.
VMFORGE_SMOKE_TOPOLOGY=1 VMFORGE_CACHE_DIR="$HOME/.cache/vmforge" go test ./internal/pipeline -run SmokePlan -v

# Atajos equivalentes y chequeos de portafolio.
make test
make smoke       # VMFORGE_CACHE_DIR se hereda si está definida.
make vet
make fmt-check
```

`make demo` compila el CLI. Si `VMFORGE_CACHE_DIR` está definida, ejecuta `go run ./cmd/vmforge build --from examples/smoke.yaml`; si no, solo valida el ejemplo e indica cómo activar el arranque. Nunca llama al LLM. `scripts/demo.sh` es una demo estrictamente offline de validación y uso (`GOPROXY=off`, sin descarga de la base).

No hay CI en GitHub Actions (se retiró para no consumir cuota). Las comprobaciones se corren en local: `gofmt -l .`, `go vet ./...` y `go test ./...`. El smoke con VM queda como comprobación explícita en un host con QEMU y, preferentemente, KVM.

## Reproducibilidad honesta

**Reproducible significa auditable y reejecutable, no bit-idéntico.** Dos builds de la misma spec pueden diferir por timestamps, metadatos del filesystem y versiones publicadas por los mirrors. El manifest registra los hashes de los artefactos efectivamente producidos y permite reconstruir desde la misma base pineada y volver a comprobar el comportamiento. Véase [ADR-0006](docs/decisions/0006-reproducible-honesto.md).

## Alcance y trabajo futuro

v1 cubre servidores Linux y stacks de aplicación. v2 suma catálogo curado de roles, topologías multi-VM con redes aisladas en userspace, verificación por rol y entre nodos, y re-verificación offline desde las imágenes guardadas. Quedan fuera de esta entrega:

- **Más roles curados (T1):** hoy existen `node-exporter`, `prometheus`, `nginx-tls`, `docker-host`, `k3s-server` y `k3s-agent`; los pedidos que no encajan en el catálogo responden `unsupported`.
- **Ejecución de la evaluación experimental** con la API real, según [docs/alcance.md](docs/alcance.md).
- **Rol ONOS (clúster SDN):** diseñado pero no incluido en esta entrega (requiere medir el artefacto, ampliar la lista de hosts de descarga permitidos y evaluar sus requisitos de memoria). OpenStack completo queda fuera por tamaño: no entra en el equipo de referencia (14 GB de RAM).
- **v3:** laboratorios de seguridad aislados con debilidades didácticas de un catálogo cerrado.

Son trabajo futuro, no funcionalidad disponible ni una promesa de esta versión ([ADR-0008](docs/decisions/0008-alcance-v1.md)).

## Decisiones técnicas

El índice de las 24 decisiones de arquitectura está en [`docs/decisions/`](docs/decisions/README.md). En particular, [ADR-0010](docs/decisions/0010-un-solo-test-de-integracion.md) explica por qué hay un único smoke real y el resto de la suite usa pruebas deterministas.

## Alcance de la investigación

Pregunta, diseño de la evaluación, límites y criterio de cierre: [docs/alcance.md](docs/alcance.md). Hipótesis y plan de análisis: [docs/hipotesis.md](docs/hipotesis.md). Decisiones: [ADR-0034](docs/decisions/0034-alcance-y-estrategia-de-evaluacion.md) y [ADR-0035](docs/decisions/0035-ablacion-de-tres-brazos-y-preregistro.md). Resultados: [docs/resultados/](docs/resultados/README.md).

## Contexto académico

Proyecto de investigación del grupo **GIRA** (Grupo de Investigación de Redes Avanzadas), asesorado por el PhD. Cesar Santivañez. Autor: Manuel Judá Aliaga Aliaga.

## Cómo citar

Ver [CITATION.cff](CITATION.cff).

## Guía de pruebas

Los comandos exactos para probar cada ejemplo, los resultados esperados (medidos con VMs reales) y los límites conocidos están en [docs/guia-de-pruebas.md](docs/guia-de-pruebas.md).

## Licencia

[MIT](LICENSE).
