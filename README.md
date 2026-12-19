# vmforge

**De una descripción en lenguaje natural a una imagen Linux verificada en una VM real.**

El LLM rellena una **VMSpec tipada**; vmforge aplica políticas, construye la imagen con QEMU/KVM, comprueba el resultado por SSH y entrega un **manifest auditable**. El modelo no ejecuta comandos en el host ni puede introducir scripts libres en la especificación.

v1 construye servidores y stacks de aplicación sobre **Ubuntu 24.04 (x86_64)**. El resultado es una imagen `.qcow2` independiente y un archivo `<imagen>.manifest.json` con la spec, hashes, versiones de paquetes, checks y tiempos.

## Cómo empezar

```bash
git clone https://github.com/judainho/vmforge.git
cd vmforge
go build ./cmd/vmforge

# Validación local: no usa LLM ni arranca una VM.
./vmforge validate examples/smoke.yaml

# Generación, build y verificación a partir de un prompt.
export LLM_API_KEY="..."
./vmforge build "Servidor Ubuntu con Nginx, Docker, usuario deploy con SSH solo por llave y firewall que solo permita 22 y 443"
```

Para construir sin llamar al LLM, usando la spec mínima del smoke:

```bash
./vmforge build --from examples/smoke.yaml
```

Las imágenes y manifests se escriben por defecto en el directorio actual.

## Requisitos

- **Go 1.27 o superior**.
- **QEMU**: `qemu-system-x86_64` y `qemu-img` disponibles en `PATH`.
- **KVM recomendado**: acceso de lectura/escritura a `/dev/kvm`. Si no está disponible, vmforge avisa y usa emulación de QEMU (TCG), considerablemente más lenta.
- **Red** para la primera descarga de la imagen cloud y para instalar los paquetes declarados desde los repositorios de Ubuntu. La base queda en caché y su SHA-256 se vuelve a comprobar antes de cada uso.
- **`LLM_API_KEY`** para los comandos que generan contenido con el LLM: `build "<prompt>"`, `spec` y `eval`. No se necesita para `build --from`, `validate`, `verify` ni `manifest`.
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

`internal/pipeline` coordina este recorrido. En el camino con prompt, los fallos vuelven al generador con `expected` y `observed`; hay validación seca antes de cada build y no se reconstruye una spec repetida. `build --from` sigue el camino offline, sin bucle de LLM.

### Mapa de paquetes

| Paquete | Responsabilidad |
| --- | --- |
| `cmd/vmforge` | CLI con Cobra, argumentos, flags y presentación de resultados. |
| `internal/spec` | Tipos de VMSpec, parseo YAML/JSON estricto y validación semántica. |
| `internal/policy` | Límites de recursos, firewall deny-by-default y allowlist opcional de paquetes. |
| `internal/render` | VMSpec → `user-data`, `meta-data` y `network-config` de cloud-init. |
| `internal/build` | Descarga y checksum de la base, overlay qcow2 y seed ISO9660 `CIDATA`. |
| `internal/runner` | QEMU/KVM o TCG, port-forwards, readiness de cloud-init y cliente SSH. |
| `internal/verify` | Derivación y ejecución de checks de paquetes, usuarios, servicios, puertos, firewall, SSH y red. |
| `internal/manifest` | Persistencia y carga del reporte de auditoría, hashes y resultados. |
| `internal/pipeline` | Orquestación de build, verificación offline, claves efímeras y bucle de corrección. |
| `internal/llm` | Interfaces `SpecGenerator`/`ScriptGenerator`, cliente HTTP OpenAI-compatible, function calling, uso y precios. |
| `internal/eval` | Suite de prompts, brazos vmforge/baseline y métricas comparativas. |

## Referencia de la CLI

Tras `go build ./cmd/vmforge`, los comandos se ejecutan como `./vmforge` desde la raíz del repositorio (o como `vmforge` si el binario está en `PATH`).

```bash
# Prompt → spec → build → VM real → checks → imagen + manifest.
./vmforge build "Servidor Ubuntu con Nginx y usuario deploy"
./vmforge build --model deepseek-v4.1-flash-1214-economy "Servidor Ubuntu con Nginx"

# Spec existente → build y verificación, sin LLM.
./vmforge build --from examples/smoke.yaml

# Prompt → spec validada en JSON; no construye una imagen.
./vmforge spec "Servidor Ubuntu con Nginx"
./vmforge spec --model deepseek-v4.1-flash-1214-economy "Servidor Ubuntu con Nginx"

# Esquema + validación semántica + políticas; imprime OK si pasa.
./vmforge validate examples/web-deploy.yaml

# Reejecuta los checks usando <imagen>.manifest.json, sin LLM.
./vmforge verify smoke.qcow2

# Imprime el manifest JSON asociado a la imagen.
./vmforge manifest smoke.qcow2

# Ejecuta los dos brazos de evaluación y muestra la tabla comparativa.
./vmforge eval --suite prompts/
./vmforge eval --suite prompts/ --model deepseek-v4.1-flash-1214-economy
```

Flags disponibles:

| Comando | Flags |
| --- | --- |
| `build` | `--from <archivo>` selecciona una spec existente; `--model <modelo>` selecciona el LLM para la forma con prompt. |
| `spec` | `--model <modelo>`. |
| `eval` | `--suite <directorio>` (obligatorio) y `--model <modelo>` para ambos brazos. |
| `validate`, `verify`, `manifest` | Sin flags propios. |

`verify` exige que el manifest esté junto a la imagen con el nombre `<imagen>.manifest.json`. `eval` ejecuta la suite de 30 prompts con la API de llmapi y VMs reales; no es un test unitario ni una demo offline. La ayuda completa está en `./vmforge --help` y `./vmforge <comando> --help`.

### Tokens y costo

`spec` imprime su JSON por stdout y un resumen de tokens y USD por stderr. Los builds con prompt incluyen el mismo resumen, y `eval` muestra tokens de entrada, salida y caché, costo por brazo y total. El manifest registra `usage` (`tokens_in`, `tokens_out`, `cache_tokens`) y `cost_usd` cuando el modelo tiene precio conocido.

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
3. vmforge arranca una **VM real**, espera el centinela `boot-finished` y entra por **SSH** con una clave efímera.
4. Cada check registra `expected`, `observed` y `passed`; la imagen está verificada solo si pasan todos.
5. El **manifest** conserva spec, baseline, hashes, versiones y resultados; `verify` los reejecuta sin LLM.

El contrato completo, incluida la allowlist base y la semántica de puertos, está en [`docs/verification.md`](docs/verification.md).

## Tests, smoke y CI

```bash
# Suite rápida: unitarios, golden files y mocks; no requiere KVM ni API.
go test ./...

# Único test de integración real: descarga/reutiliza la base y arranca QEMU.
VMFORGE_SMOKE=1 VMFORGE_CACHE_DIR="$HOME/.cache/vmforge" go test ./internal/pipeline -run Smoke -v

# Atajos equivalentes y chequeos de portafolio.
make test
make smoke       # VMFORGE_CACHE_DIR se hereda si está definida.
make vet
make fmt-check
```

`make demo` compila el CLI. Si `VMFORGE_CACHE_DIR` está definida, ejecuta `go run ./cmd/vmforge build --from examples/smoke.yaml`; si no, solo valida el ejemplo e indica cómo activar el arranque. Nunca llama al LLM. `scripts/demo.sh` es una demo estrictamente offline de validación y uso (`GOPROXY=off`, sin descarga de la base).

La CI de [`.github/workflows/ci.yml`](.github/workflows/ci.yml) comprueba `gofmt`, `go vet`, `go test` y el build del binario en `ubuntu-latest`. El smoke con VM no corre en CI: queda como comprobación explícita en un host con QEMU y, preferentemente, KVM.

## Reproducibilidad honesta

**Reproducible significa auditable y reejecutable, no bit-idéntico.** Dos builds de la misma spec pueden diferir por timestamps, metadatos del filesystem y versiones publicadas por los mirrors. El manifest registra los hashes de los artefactos efectivamente producidos y permite reconstruir desde la misma base pineada y volver a comprobar el comportamiento. Véase [ADR-0006](docs/decisions/0006-reproducible-honesto.md).

## Alcance y trabajo futuro

v1 cubre servidores Linux y stacks de aplicación. Quedan fuera de esta entrega:

- **v2:** redes multi-VM, multi-NIC, rutas y topologías con libvirt.
- **v3:** laboratorios de seguridad aislados con debilidades didácticas de un catálogo cerrado.

Son trabajo futuro, no funcionalidad disponible ni una promesa de esta versión ([ADR-0008](docs/decisions/0008-alcance-v1.md)).

## Decisiones técnicas

El índice de las 24 decisiones de arquitectura está en [`docs/decisions/`](docs/decisions/README.md). En particular, [ADR-0010](docs/decisions/0010-un-solo-test-de-integracion.md) explica por qué hay un único smoke real y el resto de la suite usa pruebas deterministas.
