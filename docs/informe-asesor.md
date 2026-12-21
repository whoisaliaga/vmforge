# vmforge: construcción y verificación de imágenes de máquinas virtuales Linux a partir de lenguaje natural

**Informe técnico de avance** · 2026-12-20
**Autor:** Manuel Judá Aliaga Aliaga (GitHub: whoisaliaga) · **Asesor:** PhD. Cesar Santivañez · **Grupo de investigación:** GIRA (Grupo de Investigación de Redes Avanzadas)
**Repositorio:** <https://github.com/whoisaliaga/vmforge> (público, licencia MIT)

> **Nota de transparencia.** El sistema se desarrolló con la ayuda de un agente de IA (flujo de trabajo con
> subagentes y verificación independiente). Este informe se redactó a partir de los registros de trabajo del
> repositorio (`odd/tasks/`, `docs/decisions/`) y de ejecuciones reales cuyos resultados se reproducen aquí sin
> redondeos favorables. **Las cifras deben ser revisadas y adoptadas por el autor antes de entregarse.** Los
> `[PENDIENTE]` que quedan corresponden a resultados que aún no existen (la evaluación con la API real).

## Resumen

vmforge es una herramienta de línea de comandos escrita en Go que convierte una descripción en lenguaje natural en
imágenes de máquinas virtuales Linux (qcow2) construidas con QEMU/KVM, **las arranca en VMs reales para verificar
que cumplen lo pedido** y entrega la imagen con un manifest auditable. El aporte central es una frontera de
seguridad: el modelo de lenguaje **no ejecuta nada**; solo elige y parametriza elementos de una especificación
tipada (una VM o una topología multi-VM compuesta por roles de un catálogo revisado), y toda ejecución dentro de
las VMs la realiza un intérprete fijo que falla cerrado. Cada construcción termina con un segundo arranque de la
imagen **tal como se entrega**, y `verified` exige que pasen tanto la VM viva como esa imagen.

Con 14 paquetes (11 643 líneas de código de producción y 17 363 de pruebas, 320 funciones de test) se construyeron y
verificaron con VMs reales: un servidor web con TLS y Docker, un laboratorio de monitoreo (Prometheus y exporters,
3 VMs) y un clúster Kubernetes ligero (k3s, 1 servidor y 2 agentes), con 59 a 63 checks por construcción más otros
tantos sobre la imagen entregada. El proceso de verificación independiente descubrió **al menos trece defectos reales**,
entre ellos que las imágenes de la primera versión se entregaban sin los paquetes ni el firewall que el propio
build había verificado. **No se ha medido todavía el desempeño del modelo de lenguaje real** (`[PENDIENTE]`,
sección 7).

## 1. Introducción

Los modelos de lenguaje generan con facilidad scripts de aprovisionamiento, pero (i) nadie garantiza que el
resultado cumpla lo pedido, (ii) ejecutar código generado sin control es un riesgo de seguridad, (iii) no hay
trazabilidad de qué se instaló y por qué, y (iv) no existen métricas que muestren si el enfoque funciona. El
público objetivo son estudiantes y profesionales de sistemas, redes y seguridad que necesitan montar entornos
Linux rápida y reproduciblemente (laboratorios, pruebas, formación).

**Objetivos.** (1) Generar imágenes Linux fiables desde lenguaje natural. (2) Verificarlas contra la intención en
VMs reales. (3) Hacerlo sin ejecutar código generado fuera de un sandbox. (4) Dejar un registro auditable.
**No objetivos de esta entrega:** interfaz web, sistemas distintos de Linux, nube pública, gestión del ciclo de
vida de VMs, generación de contenido ofensivo (ADR-0008).

## 2. Requerimientos

| Id | Requerimiento | Cobertura |
|---|---|---|
| R1 | El modelo solo rellena una especificación tipada y validada | cumplido (herramientas de función con esquema; decodificación estricta) |
| R2 | Políticas explícitas antes de construir (recursos, firewall, paquetes) | cumplido (`internal/policy`) |
| R3 | Los tests se derivan de la spec y se ejecutan en una VM real | cumplido (14 clases de check v1 y checks por rol y entre nodos) |
| R4 | Bucle de corrección con reintentos acotados | cumplido (3 intentos totales, ADR-0018) |
| R5 | Manifest auditable con hashes, versiones y resultados | cumplido (v1 y v2) |
| R6 | Evaluación medible frente a una línea base | **parcial**: suite de 30 prompts y brazo base implementados; el diseño ampliado (3 brazos, 40 prompts, preregistro) está definido en `docs/alcance.md` y **sin corrida con la API real** |
| R7 | Funcionar localmente sin servicios en la nube salvo la API del modelo | cumplido |

## 3. Arquitectura

```
Prompt ─▶ LLM (3 herramientas) ─▶ VM suelta | Topología de roles | "no soportado"
                                         │
                       validación de esquema + políticas + presupuesto de recursos del host
                                         │   (sin arrancar nada si falla; el error vuelve al modelo)
                          render declarativo (cloud-init) + intérprete fijo
                                         │
            base Ubuntu 24.04 pinneada (SHA-256) ─▶ overlay qcow2 ─▶ red virtual aislada
                                         │
                      arranque en QEMU/KVM ─▶ verificación sin privilegios (SSH)
                                         │
              aplanado de la imagen ─▶ segundo arranque "as-built" ─▶ verificación
                                         │
                                  manifest.json (auditable)
```

*Figura 1. Flujo de una construcción.*

**Decisiones de diseño principales** (33 ADRs en `docs/decisions/`):

- **El LLM no ejecuta nada.** Tres herramientas: una VM (`submit_vm_spec`), una topología con roles del catálogo
  (`submit_topology`) y `report_unsupported`. Un rol inexistente se rechaza sin arrancar VMs (39 µs medidos).
- **Catálogo cerrado de roles** (ADR-0025): recetas YAML revisadas, con fuentes **pinneadas** por SHA-256 o
  commit. El LLM no crea recetas; el universo crece por revisión humana, no por generación.
- **Acciones tipadas ejecutadas por un intérprete fijo que falla cerrado** (ADR-0026): se descartó compilar cada
  acción a un `runcmd` porque se midió que un `runcmd` fallido **no detiene** a los siguientes.
- **Verificación sin privilegios y por comportamiento** (ADR-0012): sin `sudo` ni lectura de configuración
  privilegiada; el firewall se prueba con un socket temporal y un banner desde el anfitrión.
- **Red entre VMs sin privilegios** (ADR-0028): un conmutador L2 en espacio de usuario escrito en Go sobre el
  backend `dgram` de QEMU. Se descartó el multicast de QEMU porque se midió que se une a la interfaz física.
- **Imagen entregada = imagen verificada** (ADR-0032): sincronización del disco y arranque as-built.
- **Secretos** generados por construcción, compartidos por nombre y nunca escritos en el manifest (los archivos
  que los contienen exigen modo `0600`/`0640`, regla comprobada recorriendo el árbol sintáctico de la plantilla).

| Paquete | Responsabilidad |
|---|---|
| `spec`, `policy` | VMSpec, validación estricta, políticas de recursos y firewall |
| `catalog`, `topology` | roles, parámetros tipados, topologías, presupuesto de recursos del anfitrión |
| `render` | cloud-init declarativo, intérprete embebido, plantillas |
| `build`, `runner`, `network` | imagen base y overlay, QEMU/KVM, flota por olas, conmutador L2 |
| `verify` | checks derivados de la spec, de los roles y entre nodos |
| `pipeline`, `manifest` | orquestación, verificación offline, manifest v1 y v2 |
| `llm`, `eval` | planner, costos en tokens y USD, suite de evaluación |

*Tabla 1. Paquetes del sistema.*

## 4. Implementación

- **Verificación.** 14 clases de check por VM (paquetes, usuarios, claves, sudo, servicios, puertos declarados y
  no declarados, firewall, SSH sin contraseña ni root, red) más checks aportados por cada rol (`systemd`,
  `tcp_listen`, `http_get` con `http`/`https`, `file_sha256`) y `reach` TCP **entre nodos**.
- **Catálogo actual:** `node-exporter`, `docker-host`, `nginx-tls`, `prometheus`, `k3s-server`, `k3s-agent`.
  Artefactos con versión y hash **medidos y cruzados** contra el digest publicado por cada proyecto.
- **Verificación offline** (`verify`): arranca la imagen guardada con una semilla de solo acceso, sin reinstalar nada.
- **Modelo de lenguaje:** API compatible con OpenAI (`llmapi`), modelo `deepseek-v4.1-flash-1214-economy`,
  precios 0,12 / 0,48 / 0,002 USD por millón de tokens (entrada / salida / caché); la CLI muestra tokens y USD.
  El catálogo viaja como prefijo estable del prompt para aprovechar el caché del proveedor.

## 5. Metodología de verificación

Cada etapa se construyó con pruebas primero y se **repitió de forma independiente** con VMs reales (no solo se
aceptó el reporte del autor de la tarea). Se aplicó además **prueba de mutación** a las defensas de seguridad:
se rompía a propósito una comprobación en una copia del código y se exigía que la suite fallara. Las defensas
del intérprete (verificación de hash, rechazo de rutas con `..`, https obligatorio, campos desconocidos), de los
modos de archivo y de la regla de secretos se detectaron en **todos** los casos probados (4/4 en cada serie).

## 6. Resultados medidos

Condiciones: portátil con 14 GB de RAM (≈10 GB libres), 16 CPUs, KVM con virtualización anidada, Ubuntu 26.10,
QEMU 11.0.3, imagen base Ubuntu 24.04 (SHA-256 `8b30889c…`). Tiempos de reloj, de una corrida cada uno salvo
indicación.

| Escenario | VMs | Checks vivos + as-built | Tiempo de build | Observaciones |
|---|---|---|---|---|
| VM mínima | 1 | no registrado | ≈ 55 s | línea base de la v1 (tiempo de 4 corridas: 52–57 s) |
| Nginx con paquetes (durabilidad) | 1 | 16 + 16 | no registrado | prueba de regresión del defecto #3 |
| **Ejemplo original**: Nginx, Docker, solo 22 y 443 | 1 | 23 + 23 | ≈ 67 s | puerto 80 cerrado |
| Monitoreo: 2 exporters + Prometheus | 3 | 59 + 59 | ≈ 104 s | verify offline 59/59 en 42 s; ≈ 2,5 GB de RAM |
| Multi-rol con plantillas y secretos | 3 | 60 + 60 | no registrado | verify offline 60 en 37 s (la topología de 3 VMs de referencia tardó ≈ 155 s) |
| Kubernetes ligero (1 servidor + 2 agentes) | 3 | 63 + 63 | 128–137 s | 10 construcciones verificadas tras las correcciones (4/4 por la CLI del parent y 6/6 del worker, ADR-0033); ≈ 4 GB de RAM |
| Red L2 entre 3 VMs | 3 | 6 pares de ping | no registrado | 0 % de pérdida (RTT en ADR-0028) |

*Tabla 2. Escenarios verificados con VMs reales.*

El costo del arranque as-built medido fue de **13 a 16 s por VM**. Para laboratorios de 3 nodos de 10 GB, cada
construcción ocupa ≈ 6 GB de disco. El pico de memoria más alto medido fue ≈ 4 GB sobre ≈ 10 GB libres.

### 6.1 Defectos reales descubiertos durante la verificación

| # | Defecto (medido) | Corrección |
|---|---|---|
| 1 | Un `runcmd` que falla no detiene a los siguientes | intérprete fijo que falla cerrado (ADR-0026) |
| 2 | `boot-finished` aparece aunque la instalación falle | readiness con marcadores `actions.ok/failed` |
| 3 | **Las imágenes de la v1 se entregaban sin paquetes ni firewall pese a `verified: true`** (3/3) | `sync` del guest + arranque as-built obligatorio (ADR-0032) |
| 4 | `verify` de la v1 reinstalaba y reaplicaba, ocultando el defecto 3 | `verify` observa la imagen tal como se entregó |
| 5 | `verify <ruta relativa>` fallaba (QEMU resuelve el backing file relativo al overlay) | ruta absoluta en `CreateOverlay` |
| 6 | **`disk_gb` de la spec nunca se aplicaba** (disco base de 3,5 GiB con raíz de 2,4 GiB y 4,8 MB libres: k3s llenaba el disco y fallaba con `ENOSPC`, ADR-0033) | redimensionado del overlay (imágenes de 10,0 GiB verificadas) |
| 7 | Colisión de puerto del anfitrión entre dos asignadores: 16 de 2000 construcciones (0,8 %) | asignador único que retiene los sockets; 0 de 2000 |
| 8 | La sonda de firewall usaba el primer puerto efímero (32768) | puertos fuera del rango efímero, con reintento |
| 9 | Sockets UDP efímeros < 1 s contados como listeners | regla de estabilidad: 5 observaciones consecutivas |
| 10 | Los archivos de plantilla se escribían con modo `0644` (un secreto quedaría legible) | modos cerrados y regla sobre el árbol de la plantilla |
| 11 | El multicast de QEMU se une a la interfaz física (fuga a la LAN) | conmutador L2 propio sobre loopback |
| 12 | `VMFORGE_CACHE_DIR` era ignorada por la CLI; `as_built_verified:false` se omitía del JSON | corregidos con prueba |
| 13 | **`sudo: true` nunca podía pasar la verificación**: el renderer daba sudo solo por `sudoers`, no por el grupo `sudo` que el verificador exige (afectaba a 10 de las 30 specs de referencia); hallado en el primer `build` con el LLM real | `groups: [sudo]` además de la regla `NOPASSWD` (ADR-0036); `verified: true` 16 + 16 con el LLM real |

*Tabla 3. Defectos encontrados por la verificación independiente.*

## 7. Discusión y limitaciones

- **Sin evaluación con el modelo real.** La suite (30 prompts) y el brazo de línea base existen y se probaron con
  planners simulados, pero **la evaluación no se ha corrido con la API real** (solo se validaron, el 2026-12-20, una llamada de `spec` —USD 0,000482, con un `sudo: true` no solicitado— y un `build` completo con el LLM real: `verified: true`, 16 + 16 checks, USD 0,000227); por tanto no hay aún tasa de éxito al primer
  intento, reintentos medios ni costo por imagen verificada `[PENDIENTE]`. La línea base multi-VM
  y la ablación de tres brazos (base, base + bucle, vmforge) quedaron definidas en ADR-0034 y 0035, pero no
  implementadas.
- **k3s:** no existe una prueba *sin privilegios* de que un agente se unió al clúster (requeriría `kubectl`
  privilegiado); la evidencia es conectividad al puerto 6443, servicios activos y puertos de kubelet y flannel.
- **Prometheus:** ningún check asevera que los objetivos estén `up`.
- **Certificados** de `nginx-tls`: autofirmados, aptos para laboratorios; la consola de ONOS u otras con
  credenciales por defecto no están incluidas.
- **Reproducibilidad:** es *auditable y re-ejecutable*, no idéntica bit a bit (ADR-0006).
- **Un único equipo de pruebas;** la verificación mide comportamiento observable, no demuestra ausencia de
  vulnerabilidades.
- **Interrupciones del proceso:** el equipo se apagó de forma ordenada al menos dos veces durante la sesión (el
  registro del sistema muestra `systemd-poweroff`, sin cuelgues) y el servicio de un subagente agotó su cuota; ambas se trataron como causas externas y no alteraron resultados ya verificados.

## 8. Trabajo futuro

1. **Rol ONOS** (SDN): diseñado y parcialmente explorado, **no incluido**; exige medir el artefacto, ampliar con
   cuidado la lista de hosts de descarga y evaluar su memoria. OpenStack completo queda fuera por tamaño.
2. **Evaluación v2 con la API real**, según el diseño de `docs/alcance.md` (ADR-0034 y 0035): ablación de tres brazos (base, base + bucle, vmforge) sobre 40 prompts, 3 repeticiones, hipótesis H1–H6 preregistradas y análisis de costo en USD por imagen verificada.
3. Prueba de membresía de clúster sin privilegios; check que asevere objetivos `up` en Prometheus.
4. Más roles curados (bases de datos con réplica, routers FRR, switches OVS) y laboratorios de seguridad aislados
   con debilidades didácticas de un catálogo cerrado (v3, ADR-0008).
5. Interfaz de terminal interactiva e historial de construcciones en una base SQLite.

## 9. Conclusiones

Se construyó un sistema que cumple el objetivo central: **generar imágenes y topologías de VMs desde lenguaje
natural, sin que el modelo ejecute código y comprobando en máquinas reales que la imagen entregada hace lo pedido**.
La verificación independiente fue decisiva: sin ella, el sistema habría declarado `verified: true` sobre imágenes
que no contenían lo verificado. Quedan pendientes la evaluación con el modelo real (R6) y el rol ONOS.

## Referencias

Estilo IEEE. Se citan fuentes de documentación oficial usadas para fijar versiones y comportamiento; no se
incluyen artículos científicos, porque el trabajo relacionado (generación de infraestructura con LLM) **no se ha
revisado sistemáticamente** y se declara como tarea pendiente de la revisión bibliográfica `[PENDIENTE]`.

[1] QEMU Project, "QEMU documentation." [Online]. Available: https://www.qemu.org/docs/master/. [Accessed: Dec. 20, 2026].

[2] Canonical Ltd., "cloud-init documentation." [Online]. Available: https://cloudinit.readthedocs.io. [Accessed: Dec. 20, 2026].

[3] SUSE Rancher, "K3s: Lightweight Kubernetes." [Online]. Available: https://k3s.io. [Accessed: Dec. 20, 2026].

[4] Prometheus Authors, "Prometheus: Monitoring system and time series database." [Online]. Available: https://prometheus.io. [Accessed: Dec. 20, 2026].

[5] The Go Authors, "The Go Programming Language." [Online]. Available: https://go.dev. [Accessed: Dec. 20, 2026].

[6] Canonical Ltd., "Ubuntu Cloud Images." [Online]. Available: https://cloud-images.ubuntu.com. [Accessed: Dec. 20, 2026].

## Anexo A. Reproducir los resultados

```bash
git clone https://github.com/whoisaliaga/vmforge && cd vmforge && go build -o vmforge ./cmd/vmforge
export VMFORGE_CACHE_DIR=/var/tmp/vmforge-cache TMPDIR=/var/tmp
./vmforge build --from examples/web-docker-tls.yaml     # ejemplo del pedido original
./vmforge build --from examples/lab-k3s.yaml            # clúster k3s de 3 VMs
./vmforge verify lab-k3s && ./vmforge manifest lab-k3s
```

Los comandos completos y los resultados esperados están en `docs/guia-de-pruebas.md`.

## Anexo B. Índice de decisiones (ADR)

Los 36 registros en `docs/decisions/` documentan cada decisión con su contexto, alternativas descartadas y,
cuando corresponde, la medición que la motivó. Los más relevantes para este informe: 0004, 0005, 0012, 0018,
0019, 0025–0028, 0030–0036 (la evaluación se define en 0034 y 0035).

## Pendientes de este informe

- [PENDIENTE] Evaluación con la API real (tasa de éxito, reintentos, costo en USD) y su tabla comparativa,
  según `docs/alcance.md`.
- [PENDIENTE] Revisión bibliográfica del trabajo relacionado (generación de infraestructura con LLM) para la
  sección de referencias.
- [PENDIENTE] Revisión y adopción de las cifras por el autor.
