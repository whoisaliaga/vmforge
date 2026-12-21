# vmforge — v1

Objetivo: CLI en Go que convierte una descripción en lenguaje natural en una imagen qcow2 construida con QEMU/KVM, verificada y con manifest reproducible.
Branch: `feat/vmforge-v1` · Delivery: `ask-on-risk` · Test runner: `go test ./...`

## Specs

S1 — Comando y resultado:
```
vmforge build "Servidor Ubuntu con Nginx, Docker, usuario deploy con SSH solo por llave y firewall que solo permita 22 y 443"
```
Resultado: una imagen `.qcow2` verificada, más un `manifest.json` con todo lo necesario para auditarla y reproducirla.

S2 — No-objetivos (v1):
```
- Interfaz web.
- Soporte de Windows u otros sistemas distintos de Linux.
- Despliegue en AWS/GCP/Azure.
- Gestión del ciclo de vida de las VMs (solo construir y verificar).
- Generación de exploits o contenido ofensivo.
```

S3 — Aporte:
```
1. **El LLM no ejecuta nada.** Solo rellena una especificación tipada y validada.
2. **Verificación contra la intención.** Los tests se derivan de la spec y se ejecutan en una VM real.
3. **Bucle de corrección.** Los fallos reales vuelven al LLM para reintentar con contexto.
4. **Políticas explícitas** de seguridad aplicadas antes de construir.
5. **Reproducibilidad y auditoría** mediante un manifest.
6. **Evaluación medible** frente a una línea base (LLM generando scripts directamente).
```

S4 — VMSpec:
```yaml
name: web-deploy
base: ubuntu-24.04
resources: { cpus: 2, memory_mb: 2048, disk_gb: 20 }
packages: [nginx, docker.io]
users:
  - name: deploy
    ssh_keys: ["<clave pública>"]
    sudo: false
services: [nginx, docker]
firewall:
  default: deny
  allow: [{ port: 22, proto: tcp }, { port: 443, proto: tcp }]
network:
  interfaces: [{ name: eth0, mode: dhcp }]
```
Claude responde mediante **tool use** con este esquema, así que la salida es válida o se rechaza.

S5 — Políticas de seguridad:
```
- Solo paquetes de repositorios oficiales de la distro (lista configurable).
- Sin comandos arbitrarios ni scripts libres en la spec.
- Sin contraseñas en texto plano; SSH por llave por defecto y login root deshabilitado.
- Firewall con política de denegación por defecto.
- Límites de recursos (CPU, RAM, disco).
- Los intentos de violar una política se registran y se rechazan.
```

S6 — Verificación:
```
- Puertos declarados escuchan, y los no declarados no.
- Servicios activos (`systemctl is-active`).
- Usuarios y permisos correctos.
- Reglas de firewall efectivas.
- SSH solo por llave.
- Conectividad de red según las interfaces definidas.
```
Si algo falla, se envía al LLM un informe estructurado (qué se esperaba, qué se observó) y se genera una spec corregida, hasta 3 intentos.

S7 — Manifest:
```
`manifest.json` incluye: prompt original, spec final, versión del modelo, hash de la imagen base y de la resultante, versiones de paquetes, resultados de cada test, número de reintentos y tiempos. Permite auditar y reconstruir la imagen.
```

S8 — Cobertura de tipos de VM:
```
| Tipo | Versión | Descripción |
|---|---|---|
| Servidores base Linux | v1 | Paquetes, usuarios, SSH, firewall |
| Stacks de aplicación | v1 | Docker host, Nginx, base de datos |
| Laboratorios de red | v2 | Multi-NIC, rutas, luego topologías multi-VM con redes libvirt |
| Entornos de seguridad | v3 | Máquinas aisladas en red solo-host, con debilidades didácticas de un catálogo cerrado (no exploits generados por IA) |
```

S9 — Interfaz CLI:
```
vmforge build "<descripción>"     # genera, construye y verifica
vmforge spec "<descripción>"      # solo genera y muestra la spec
vmforge validate spec.yaml        # valida contra esquema y políticas
vmforge build --from spec.yaml    # construye desde una spec existente
vmforge verify <imagen>           # re-ejecuta las pruebas
vmforge eval --suite prompts/     # corre la evaluación y reporta métricas
vmforge manifest <imagen>         # muestra el reporte de auditoría
```

S10 — Evaluación:
```
- Conjunto de **30 a 50 prompts** con dificultad creciente.
- Métricas: éxito al primer intento, éxito tras reintentos, número medio de reintentos, tiempo total, coste de API, violaciones de política bloqueadas.
- **Línea base:** el mismo LLM generando un script directamente, sin spec, tests ni reintentos.
- El resultado es una tabla comparativa que respalda el aporte.
```

S11 — Stack:
```
- **Lenguaje:** Go.
- **CLI:** cobra.
- **LLM:** SDK de Anthropic para Go, con tool use.
- **Virtualización:** QEMU/KVM, `qemu-img`, cloud-init, imágenes cloud oficiales de Ubuntu 24.04.
- **Verificación:** cliente SSH nativo de Go (`x/crypto/ssh`) y checks propios.
- **Escaneo (opcional):** Trivy u OpenSCAP.
- **Tests:** `go test`, con mocks del LLM para pruebas deterministas.
```

S12 — Hoja de ruta:
```
| Fase | Contenido | Resultado |
|---|---|---|
| 0 | Esqueleto del repo, CLI, tipos de spec | Compila y valida specs a mano |
| 1 | Cliente de Claude + spec + render de cloud-init | `vmforge spec` funcional |
| 2 | Build con QEMU y boot de prueba | Primera imagen que arranca |
| 3 | Verificación y bucle de corrección | Imágenes verificadas |
| 4 | Políticas y manifest | Seguridad y auditoría |
| 5 | Evaluación y línea base | Métricas publicables |
| 6 | Redes (multi-NIC y topologías) | Laboratorios de red |
| 7 | Entornos de seguridad aislados | Catálogo didáctico |
| 8 | Pulido | README, demo en video, documentación |
```

S13 — Riesgos y mitigación:
```
| Riesgo | Mitigación |
|---|---|
| El LLM genera specs inválidas o inseguras | Esquema estricto, políticas y reintentos acotados |
| Builds lentos | Cachear la imagen base y usar overlays qcow2 |
| Falta de KVM en el host | Detectarlo al inicio; fallback a emulación lenta con aviso |
| Coste de API | Límite de reintentos, caché de specs y modelo configurable |
| Dependencia de la red para descargar imágenes | Verificación por checksum y caché local |
| Alcance excesivo | Entregar por fases; v1 solo servidores y stacks |
```

S14 — Criterios de éxito:
```
- Una persona nueva puede ejecutar `vmforge build` con un prompt y obtener una imagen verificada.
- Al menos el 80 % de los prompts de la suite pasa tras reintentos, y se demuestra una mejora clara frente a la línea base.
- Cero ejecuciones de código arbitrario fuera del sandbox.
- Repositorio con documentación, diagrama, tests y un video de demostración.
```

S15 — Entregables de portafolio:
```
Repositorio en GitHub, binario publicado, README con arquitectura y ejemplos, informe de evaluación con la tabla de resultados, y una demo corta.
```

A1 — [Assumption] Readiness: la VM está "lista" cuando cloud-init terminó (centinela `/var/lib/cloud/instance/boot-finished` vía SSH), no cuando sshd responde; con timeout duro.
A2 — [Assumption] Verificación de puertos: "declarado → debe escuchar" y "no declarado → solo contra allowlist base configurable"; no se afirma "nada más escucha" a ciegas (refina S6 bullet 1 según comportamiento de imagen stock).
A3 — [Assumption] Renderer sin shell: cloud-init declarativo (`packages:`, `users:`, `write_files:`, `ufw`), cero `runcmd`; nombres validados `^[a-z0-9.+_-]+$`.
A4 — [Assumption] Línea base evaluada con el mismo arnés y mismos checks; métrica = "imagen verificablemente correcta".
A5 — [Assumption] "Reproducible" = auditable y re-ejecutable; sin prometer hash bit-idéntico.
A6 — [Assumption] Bucle de corrección con validación seca previa y cap de 3 intentos; solo reconstruye si la spec cambió.
A7 — [Assumption] v2/v3 fuera de v1; interfaces de `runner`/`manifest` extensibles sin planificar libvirt.
A8 — [Assumption] LLM aislado tras interfaz `SpecGenerator`.
A9 — [Assumption] Semilla cloud-init: sin `cloud-localds` en el host; resuelta en el spike → ADR-0011: ISO9660 `CIDATA` propio en Go.
A10 — [Assumption] Un solo test de integración real ("smoke", sin paquetes); el resto golden/mock.

S16 — Proveedor LLM (L5.1): `POST https://api.llmapi.ai/v1/chat/completions`, `Authorization: Bearer $LLM_API_KEY`, modelo `deepseek-v4.1-flash-1214-economy` (ADR-0023).
S17 — Precios visibles en la interfaz (L5.2): tokens y USD; precios por 1M: input 0.12, output 0.48, cache 0.002 (ADR-0024).

## Tasks

- T1 — Spike de boot: imagen cloud Ubuntu 24.04, semilla cloud-init, KVM; medir readiness (centinela boot-finished), puertos stock, método de semilla. Linked: S11, S12(fase 2), A1, A9. Route: inline. Status: done (evidencia D5).
- T2 — `docs/verification.md`: clases de check, allowlist base, definición de "verificada", arnés de línea base. Linked: S6, S10, A2, A4. Route: inline. Status: done (evidencia D6).
- T3 — Esqueleto Go: `cmd/vmforge`, `internal/spec` (tipos + validación + `^[a-z0-9.+_-]+$`), `internal/policy`. Linked: S4, S5, S9, S12(0,4), A3, A7, A8. Route: gentle-ai-worker. Status: done (evidencia D7; commit e82840a).
- T4 — `internal/render`: cloud-init declarativo, cero `runcmd`. Linked: S4, S5, A3. Route: gentle-ai-worker. Status: done (evidencia D9; commit 554654e).
- T5 — `internal/build`: cache de base + SHA-256, overlay qcow2, semilla. Linked: S4, S12(2), S13. Route: gentle-ai-worker. Status: done (evidencia D11; commit d72d9db).
- T6 — `internal/runner`: QEMU/KVM headless, `WaitReady` con centinela, timeout. Linked: S12(2), A1. Route: gentle-ai-worker. Status: done (evidencia D12; commit dcb574e).
- T7 — `internal/verify`: checks derivados de la spec (servicios, usuarios, puertos declarados, firewall, ssh). Linked: S6, A2. Route: gentle-ai-worker. Status: done (evidencia D13; commit 85ab948).
- T8 — `internal/manifest` + `internal/pipeline` (sin LLM) + CLI `build --from` / `verify <imagen>` / `manifest <imagen>` offline. Linked: S7, S9, A5, S14. Route: gentle-ai-worker. Status: done (evidencia D15; commit 6762275).
- T9 — `internal/llm`: `SpecGenerator` + Claude tool use + bucle de corrección con validación seca y cap. Linked: S3, S12(1,3), A6, A8. Route: gentle-ai-worker. Status: done (evidencia D17; commit 5e6c3ed).
- T10 — `internal/eval`: suite 30-50 prompts + línea base mismo arnés + métricas. Linked: S10, S13, A4. Route: gentle-ai-worker. Status: done (evidencia D19; commit ad3269f).
- T11 — Tests: golden/mocks + smoke de integración (sin paquetes). Linked: S11, S14, A10. Route: gentle-ai-worker. Status: done (evidencia D20; commit 52aa10a).
- T12 — README, arquitectura, CI, demo. Linked: S14, S15. Route: gentle-ai-worker. Status: done (evidencia D21; commit 0406b5f).
- T13 — Proveedor LLM llmapi OpenAI-compatible (reemplaza Anthropic SDK) + `LLM_API_KEY` / `LLM_BASE_URL` / modelo default. Linked: S16, ADR-0023. Route: gentle-ai-worker. Status: done (evidencia D24; commit b0538aa).
- T14 — Precios tokens/USD en CLI, manifest y eval. Linked: S17, ADR-0024. Route: gentle-ai-worker. Status: done (evidencia D24; commit b0538aa).

## Log

L1 (2026-12-19) — Pedido original del usuario (verbatim):

> # Proyecto: **vmforge**
> *(nombre provisional)*
>
> ## 1. Resumen
> Herramienta de línea de comandos escrita en Go que convierte una descripción en lenguaje natural en una **imagen de VM (qcow2) construida con QEMU/KVM**, la prueba automáticamente contra lo que se pidió y entrega la imagen con un **reporte reproducible**.
>
> Ejemplo:
> ```
> vmforge build "Servidor Ubuntu con Nginx, Docker, usuario deploy con SSH solo por llave y firewall que solo permita 22 y 443"
> ```
> Resultado: una imagen `.qcow2` verificada, más un `manifest.json` con todo lo necesario para auditarla y reproducirla.
>
> ## 2. Problema
> Los LLM generan scripts de aprovisionamiento con facilidad, pero:
> - Nadie garantiza que el resultado cumpla lo pedido.
> - Ejecutar código generado sin control es un riesgo de seguridad.
> - No hay trazabilidad: es difícil saber qué se instaló y por qué.
> - No existen métricas que muestren si el enfoque funciona.
>
> ## 3. Aporte
> El valor no está en "traducir texto a configuración", sino en:
> 1. **El LLM no ejecuta nada.** Solo rellena una especificación tipada y validada.
> 2. **Verificación contra la intención.** Los tests se derivan de la spec y se ejecutan en una VM real.
> 3. **Bucle de corrección.** Los fallos reales vuelven al LLM para reintentar con contexto.
> 4. **Políticas explícitas** de seguridad aplicadas antes de construir.
> 5. **Reproducibilidad y auditoría** mediante un manifest.
> 6. **Evaluación medible** frente a una línea base (LLM generando scripts directamente).
>
> ## 4. Objetivos y no-objetivos
> **Objetivos**
> - Generar imágenes Linux fiables a partir de lenguaje natural.
> - Cubrir cuatro categorías: servidores base, stacks de aplicación, laboratorios de red y (en fases posteriores) entornos de seguridad.
> - Funcionar localmente, sin servicios en la nube salvo la API de Claude.
> - Ser un portafolio demostrable: código limpio, tests, documentación y resultados medidos.
>
> **No-objetivos (v1)**
> - Interfaz web.
> - Soporte de Windows u otros sistemas distintos de Linux.
> - Despliegue en AWS/GCP/Azure.
> - Gestión del ciclo de vida de las VMs (solo construir y verificar).
> - Generación de exploits o contenido ofensivo.
>
> ## 5. Usuario objetivo
> Estudiantes y profesionales de sistemas, redes y seguridad que necesitan montar entornos Linux rápido y de forma reproducible (laboratorios, pruebas, formación).
>
> ## 6. Arquitectura
> ```
> Prompt ─▶ Claude API (tool use) ─▶ VMSpec (JSON)
>                                        │
>                               Validación de esquema
>                                        │
>                               Motor de políticas
>                                        │
>                      Renderer: cloud-init + red + disco
>                                        │
>                  Build: imagen base + overlay qcow2
>                                        │
>              Boot de prueba en QEMU headless (sandbox)
>                                        │
>          Verificación: SSH, puertos, servicios, firewall
>               │ falla                         │ pasa
>    errores estructurados ─▶ Claude     Escaneo opcional
>    (máx. 3 reintentos)                  + manifest + salida
> ```
>
> ### Componentes
> | Paquete | Responsabilidad |
> |---|---|
> | `cmd/vmforge` | Punto de entrada y CLI (cobra) |
> | `internal/spec` | Tipos de la VMSpec, validación y esquema JSON |
> | `internal/llm` | Cliente de Claude, prompts, tool use, reintentos |
> | `internal/policy` | Reglas: paquetes permitidos, SSH, sin contraseñas en claro |
> | `internal/render` | Spec → cloud-init (user-data, meta-data, network-config) |
> | `internal/build` | Descarga y verificación de imagen base, overlay qcow2, ISO seed |
> | `internal/runner` | Lanzamiento y control de QEMU/KVM |
> | `internal/verify` | Checks por SSH y red, derivados de la spec |
> | `internal/manifest` | Registro de prompt, spec, hashes y resultados |
> | `internal/eval` | Ejecución del conjunto de prompts de prueba y métricas |
>
> ## 7. La especificación (VMSpec)
> Un documento estructurado, por ejemplo:
> ```yaml
> name: web-deploy
> base: ubuntu-24.04
> resources: { cpus: 2, memory_mb: 2048, disk_gb: 20 }
> packages: [nginx, docker.io]
> users:
>   - name: deploy
>     ssh_keys: ["<clave pública>"]
>     sudo: false
> services: [nginx, docker]
> firewall:
>   default: deny
>   allow: [{ port: 22, proto: tcp }, { port: 443, proto: tcp }]
> network:
>   interfaces: [{ name: eth0, mode: dhcp }]
> ```
> Claude responde mediante **tool use** con este esquema, así que la salida es válida o se rechaza.
>
> ## 8. Políticas de seguridad
> - Solo paquetes de repositorios oficiales de la distro (lista configurable).
> - Sin comandos arbitrarios ni scripts libres en la spec.
> - Sin contraseñas en texto plano; SSH por llave por defecto y login root deshabilitado.
> - Firewall con política de denegación por defecto.
> - Límites de recursos (CPU, RAM, disco).
> - Los intentos de violar una política se registran y se rechazan.
>
> ## 9. Verificación
> Cada elemento de la spec genera comprobaciones:
> - Puertos declarados escuchan, y los no declarados no.
> - Servicios activos (`systemctl is-active`).
> - Usuarios y permisos correctos.
> - Reglas de firewall efectivas.
> - SSH solo por llave.
> - Conectividad de red según las interfaces definidas.
>
> Si algo falla, se envía al LLM un informe estructurado (qué se esperaba, qué se observó) y se genera una spec corregida, hasta 3 intentos.
>
> ## 10. Manifest reproducible
> `manifest.json` incluye: prompt original, spec final, versión del modelo, hash de la imagen base y de la resultante, versiones de paquetes, resultados de cada test, número de reintentos y tiempos. Permite auditar y reconstruir la imagen.
>
> ## 11. Cobertura de tipos de VM
> | Tipo | Versión | Descripción |
> |---|---|---|
> | Servidores base Linux | v1 | Paquetes, usuarios, SSH, firewall |
> | Stacks de aplicación | v1 | Docker host, Nginx, base de datos |
> | Laboratorios de red | v2 | Multi-NIC, rutas, luego topologías multi-VM con redes libvirt |
> | Entornos de seguridad | v3 | Máquinas aisladas en red solo-host, con debilidades didácticas de un catálogo cerrado (no exploits generados por IA) |
>
> ## 12. Interfaz CLI
> ```
> vmforge build "<descripción>"     # genera, construye y verifica
> vmforge spec "<descripción>"      # solo genera y muestra la spec
> vmforge validate spec.yaml        # valida contra esquema y políticas
> vmforge build --from spec.yaml    # construye desde una spec existente
> vmforge verify <imagen>           # re-ejecuta las pruebas
> vmforge eval --suite prompts/     # corre la evaluación y reporta métricas
> vmforge manifest <imagen>         # muestra el reporte de auditoría
> ```
>
> ## 13. Evaluación
> - Conjunto de **30 a 50 prompts** con dificultad creciente.
> - Métricas: éxito al primer intento, éxito tras reintentos, número medio de reintentos, tiempo total, coste de API, violaciones de política bloqueadas.
> - **Línea base:** el mismo LLM generando un script directamente, sin spec, tests ni reintentos.
> - El resultado es una tabla comparativa que respalda el aporte.
>
> ## 14. Stack
> - **Lenguaje:** Go.
> - **CLI:** cobra.
> - **LLM:** SDK de Anthropic para Go, con tool use.
> - **Virtualización:** QEMU/KVM, `qemu-img`, cloud-init, imágenes cloud oficiales de Ubuntu 24.04.
> - **Verificación:** cliente SSH nativo de Go (`x/crypto/ssh`) y checks propios.
> - **Escaneo (opcional):** Trivy u OpenSCAP.
> - **Tests:** `go test`, con mocks del LLM para pruebas deterministas.
>
> ## 15. Hoja de ruta
> | Fase | Contenido | Resultado |
> |---|---|---|
> | 0 | Esqueleto del repo, CLI, tipos de spec | Compila y valida specs a mano |
> | 1 | Cliente de Claude + spec + render de cloud-init | `vmforge spec` funcional |
> | 2 | Build con QEMU y boot de prueba | Primera imagen que arranca |
> | 3 | Verificación y bucle de corrección | Imágenes verificadas |
> | 4 | Políticas y manifest | Seguridad y auditoría |
> | 5 | Evaluación y línea base | Métricas publicables |
> | 6 | Redes (multi-NIC y topologías) | Laboratorios de red |
> | 7 | Entornos de seguridad aislados | Catálogo didáctico |
> | 8 | Pulido | README, demo en video, documentación |
>
> ## 16. Riesgos y mitigación
> | Riesgo | Mitigación |
> |---|---|
> | El LLM genera specs inválidas o inseguras | Esquema estricto, políticas y reintentos acotados |
> | Builds lentos | Cachear la imagen base y usar overlays qcow2 |
> | Falta de KVM en el host | Detectarlo al inicio; fallback a emulación lenta con aviso |
> | Coste de API | Límite de reintentos, caché de specs y modelo configurable |
> | Dependencia de la red para descargar imágenes | Verificación por checksum y caché local |
> | Alcance excesivo | Entregar por fases; v1 solo servidores y stacks |
>
> ## 17. Criterios de éxito
> - Una persona nueva puede ejecutar `vmforge build` con un prompt y obtener una imagen verificada.
> - Al menos el 80 % de los prompts de la suite pasa tras reintentos, y se demuestra una mejora clara frente a la línea base.
> - Cero ejecuciones de código arbitrario fuera del sandbox.
> - Repositorio con documentación, diagrama, tests y un video de demostración.
>
> ## 18. Entregables de portafolio
> Repositorio en GitHub, binario publicado, README con arquitectura y ejemplos, informe de evaluación con la tabla de resultados, y una demo corta.
>
> ---
>
> Para empezar la fase 0 aún necesito: distro del host, si tienes KVM (`ls /dev/kvm`) y tu versión de Go (`go version`). Con eso creo el esqueleto del repositorio.

L2 (2026-12-19) — "No seria correcto solucionar las tres cosas que rompen la v1 y las otras correcciones?"

L3 (2026-12-19) — "Qué me recomiendas? Cual seria la desición tecnológica más profesional?"

L4 (2026-12-19) — "Entonces si ya tenemos definido eso, podemos empezar en el trabajo? O todavia no?"

D1 (2026-12-19) — Host verificado: Ubuntu 26.10 (x86_64, virt), Go 1.27.1, `/dev/kvm` rw OK (ACL), QEMU 11.0.3, `qemu-img` OK, `cloud-init` presente; faltan `cloud-localds` y herramientas ISO; sin libvirt. → condiciona A9.

D2 (2026-12-19) — Diseño aceptado tras L2/L3 (assumptions A1–A10): secuencia spike de boot → `docs/verification.md` → corte vertical; v2/v3 fuera de v1.

D3 (2026-12-19) — Inicio de trabajo autorizado (L4). T1 (spike de boot) in_progress.

D21 (2026-12-19) — T12 cerrado (gentle-ai-worker; verificado por el parent): `README.md` en español (arquitectura, requisitos, referencia CLI real, ejemplos, verificación, tests, reproducibilidad honesta, ADR index), `Makefile` (build/test/smoke/vet/fmt-check/demo), CI `.github/workflows/ci.yml` (Go 1.27.1; gofmt/vet/test/build, sin smoke KVM), `examples/web-deploy.yaml` (S4, ssh_keys vacío) y `examples/smoke.yaml` validados por CLI (`OK`), `scripts/demo.sh` offline, `cmd/vmforge/examples_test.go`. `go test ./...`: 11 paquetes OK; vet/fmt limpios; demo OK. Commit 0406b5f.

D22 (2026-12-19) — v1 cerrada en código (T1–T12 done). Pendientes fuera de esta sesión (requieren decisión/credenciales del usuario): medida real de la eval con `ANTHROPIC_API_KEY` (suite de 30 prompts, ambos brazos; ~40 boots de VM), push/PR a GitHub, binario publicado, video demo. Smoke real PASS 39.4 s.

D20 (2026-12-19) — T11 cerrado (gentle-ai-worker; smoke re-ejecutado por el parent: PASS 39.4s): `internal/pipeline/smoke_test.go` gated por `VMFORGE_SMOKE=1`; primer boot real del pipeline completo (render→seed ISO→cloud-init→WaitReady→verify→flatten→manifest→`RunVerify` offline). 3 bugs de integración corregidos: (1) Ubuntu renombra NIC a ens3 → Netplan `match` por MAC 52:54:00:12:34:56 + `set-name` (ADR-0021); (2) `udp/68` de DHCP se tolera sólo si la spec declara DHCP (ADR-0020); (3) probe default-deny por banner, no por connect, porque hostfwd acepta el TCP aunque el guest bloquee (ADR-0022). `go test ./...`: 11 paquetes OK; vet limpio. Commit 52aa10a.

D19 (2026-12-19) — T10 cerrado (gentle-ai-worker): suite `prompts/01..30-*.yaml` (30 prompts en español + spec de referencia validada); `internal/eval` con `LoadSuite`, métricas/agregación, tabla markdown + JSON, `Arm` inyectable, brazo vmforge sobre `pipeline.RunPrompt` y brazo base con `internal/llm.ScriptGenerator` (Claude, texto plano, fences) ejecutando el script en VM stock con usuario temporal root-capaz y verificación contra la spec de referencia; `vmforge eval --suite prompts/ --model`. `go test ./...`: 11 paquetes OK; vet limpio. Commit ad3269f.

D17 (2026-12-19) — T9 cerrado (gentle-ai-worker): `internal/llm` (`SpecGenerator` interfaz angosta + `FeedbackItem` estructurado, Claude con tool use `submit_vm_spec` y schema JSON de VMSpec + decodificación estricta, modelo configurable `--model`/`VMFORGE_MODEL` default `claude-sonnet-5-5` del SDK v1.84.0, API key por `ANTHROPIC_API_KEY`, fake determinista), `pipeline.RunPrompt` (3 intentos totales ADR-0018, validación seca previa, sin rebuild si la spec no cambió, feedback de checks), CLI `spec` y `build "<prompt>"` funcionales. `go test ./...`: 10 paquetes OK; vet limpio. Commit 5e6c3ed.

D18 (2026-12-19) — ADR-0019: evaluación con suite `prompts/NN-slug.yaml` (prompt + spec de referencia), ambos brazos verificados contra los mismos checks; brazo base con usuario root-capaz temporal en su VM; métricas y tabla comparativa.

D15 (2026-12-19) — T8 cerrado (gentle-ai-worker): `internal/manifest` (S7, JSON atomic, `PathForImage`=`<img>.manifest.json`, `SHA256File`), `internal/pipeline` (`RunBuild`: validación+política, clave ed25519 efímera 0600, forwards tcp/udp por allow + deny-probe, build→runner→verify, versiones de paquetes, flatten a `<out>/<name>.qcow2`, manifest; `RunVerify` offline con overlay sobre la imagen y clave nueva), CLI `build --from` / `verify` / `manifest` funcionales (exit 1 si la verificación falla), spec exige ≥1 usuario. `go test ./...`: 9 paquetes OK; vet limpio. Commit 6762275.

D16 (2026-12-19) — ADR-0018: bucle de corrección = 3 intentos totales (1 inicial + 2 reintentos), validación seca previa sin boot, sólo reconstruye si la spec cambió.

D13 (2026-12-19) — T7 cerrado (gentle-ai-worker): `internal/verify` con `Check`/`Listener`/`DefaultBaseline`, `Observed`, `Prober`, `Evaluate` puro (las 14 clases de check del contrato), `Observe`/`Verify` y prober concreto contra `runner.VM` (SSH, sondeos comportamentales, reachability por hostfwd, probe default-deny con socket temporal). 9 tests top-level + 23 subtests; `go test ./...`: 7 paquetes OK; vet limpio. Commit 85ab948.

D14 (2026-12-19) — ADR-0017: `spec.Validate` exige al menos un usuario declarado (verificación entra como usuario declarado; ADR-0012/0013).

D12 (2026-12-19) — T6 cerrado (gentle-ai-worker): `internal/runner` con `Start` (argv directo sin shell, detección de KVM y aviso de fallback a emulación, puerto SSH libre automático, ExtraHostForwards), `WaitReady` (SSH + centinela `boot-finished`, timeout duro), `Dial`/`Run` (x/crypto/ssh v0.62.0), `Stop` (SIGTERM+SIGKILL, reap). 6 tests unitarios sin KVM ni VM real. `go test ./...`: 6 paquetes OK; vet limpio. Commit dcb574e.

D11 (2026-12-19) — T5 cerrado (gentle-ai-worker): `internal/build` con catálogo pineado (ADR-0016), `EnsureBase` (descarga+hash+rename atómico, re-verificación en caché), writer ISO9660 `CIDATA` en Go puro con archivos multi-sector y network-config opcional, `CreateOverlay` con `qemu-img` y `Build` end-to-end; 18 tests offline (httptest + base qcow2 mínima). `go test ./...`: 5 paquetes OK; vet limpio. Commit d72d9db.

D9 (2026-12-19) — T4 cerrado (gentle-ai-worker): `internal/render` (Render con Options{BuildPublicKey,InstanceID} y Seed{UserData,MetaData,NetworkConfig}) — user-data declarativo, `runcmd` acotado a plantillas fijas ufw, inyección de clave de build, sudo true/false, network-config v2; `spec.Name` validado como DNS label (`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`); `spec.ValidSSHPublicKey` exportado. `go test ./...`: 4 paquetes OK; vet limpio.

D10 (2026-12-19) — ADR-0016: base `ubuntu-24.04` pineada a URL fechada `https://cloud-images.ubuntu.com/noble/20261215/noble-server-cloudimg-amd64.img` (verificada 200 y mismo content-length) con SHA-256 8b30889c…; caché local con verificación.

D8 (2026-12-19) — ADR-0015 (supersede parcial de 0004): en la imagen cloud `ufw` está instalado y `ufw.service` enabled, `ufw.conf` trae `ENABLED=no` y `DEFAULT_INPUT_POLICY="DROP"`. El renderer puede emitir `runcmd` sólo con plantillas fijas y valores tipados (puerto int, proto enum); nunca texto libre de la spec.

D7 (2026-12-19) — T3 cerrado (gentle-ai-worker): `go.mod` module `github.com/whoisaliaga/vmforge`; `cmd/vmforge` (`validate` funcional + stubs S9); `internal/spec` (parse estricto KnownFields, validación, claves SSH, CIDR); `internal/policy` (límites, default-deny, allowlist configurable). `go test ./...`: 3 paquetes OK; `go vet ./...` limpio. Commits ae713ac (docs) y e82840a (código).

D6 (2026-12-19) — T2 cerrado: `docs/verification.md` v1 (contrato de verificación: 14 clases de check, allowlist base, política SSH, definición de "verificada" y de fallo de build). ADRs: 0012 (verificación sin privilegios por comportamiento), 0013 (clave de build efímera), 0014 (puerto declarado = firewall.allow; allowlist base 22/tcp any + 53 loopback). El mismo contrato y arnés para el brazo vmforge y el brazo base.

D5 (2026-12-19) — T1 cerrado (spike de boot):
- Semilla: ISO9660 mínimo propio (`LABEL=CIDATA`, entradas `USER-DATA;1`/`META-DATA;1`), leído por cloud-init (`DataSourceNoCloud [seed=dmi,/dev/vdb]`). ADR-0011 aceptada.
- Overlay limpio + seed ISO: SSH auth 11.6 s, `boot-finished` 13.0 s desde el arranque de QEMU; `cloud-init status: done`; hostname `vmforge-spike`; usuario `deploy` por llave.
- Allowlist base stock: `22` (sshd, v4/v6) y `53` (systemd-resolved, 127.0.0.53 y 127.0.0.54). Sin otros LISTEN.
- Semilla HTTP nocloud-net también validó (21.4 s) pero se descarta por red/servidor (ADR-0011).
- Gotcha: overlay reutilizado entre datasources distintos deja estado de cloud-init y `ssh.service` falla al boot siguiente; cada build usa overlay limpio. Seed ext4 con `LABEL=cidata` ignorado.

D4 (2026-12-19) — Spike T1, evidencia parcial:
- Semilla ext4 `LABEL=cidata` **ignorada** por cloud-init: `DataSourceNoCloud._get_devices` sólo intersecta `TYPE=vfat`/`TYPE=iso9660` con `LABEL=cidata` (cloud-init 26.2).
- Semilla HTTP (`-smbios 'type=1,serial=ds=nocloud-net;s=http://10.0.2.2:8000/'`) **OK**: usuario `deploy` por llave, hostname `vmforge-spike`, `cloud-init status: done`. Reloj host desde el arranque de QEMU: SSH auth 21.2 s, boot-finished 21.4 s.
- Puertos stock: `127.0.0.53:53`, `127.0.0.54:53` (systemd-resolved), `0.0.0.0:22`, `[::]:22`. Allowlist base candidata: 22, 53.
- Cloud-init terminó a ~11.5 s de uptime del kernel en el boot anterior.

L5 (2026-12-19) — Pedido del usuario (verbatim):

> 1. Con respecto al modelo, debemos utilizar via API del proovedor de llmapi, el cual le brindare la información a continuación: El modelo a usar es el siguiente: deepseek-v4.1-flash-1214-economy, además la documentación de la API: curl -X POST https://api.llmapi.ai/v1/chat/completions \
>   -H "Content-Type: application/json" \
>   -H "Authorization: Bearer $LLM_API_KEY" \
>   -d '{
>   "model": "gpt-4o",
>   "messages": [
>     {"role": "user", "content": "Hello, how are you?"}
>   ]
> }' .
> 2. Seria bueno que desde la interfaz se vea el precio tanto de dolares y tokens. Para eso te daré los precios del modelo que indique: Input: 0.12, output:0.48 y cache: 0.002 , todo para 1M.
> 3. Estamos considerando todos los escenarios para la personalización de la VM? Qué necesitamos para configurar por ejemplo, supongamos que un usuario solicita quiero una imagen de VM de headnode de Onos y de workers tambien para Onos ,hablando de SDN, o de Openstack. Tambien si el usuario indica que quiere desplegar cierto repositorio?. Debemos considerarlo.
> 4. Entiendo que tenemos un mejor verificación que el modelo digital, pero para las nuevas especificaciones, cómo cambia?
> 5. Implementemos una estretagia para ser más eficiente, seria buena idea probar varios modelos?
> 6. Debemos implementar un diseño de UI/UX completo,al estilo de Opencode, el cual es muy "bonito". Con opciones y ello. Para eso debemos investigar.
> 7. Es buena idea poder implementar una base de datos.
> 8. Ahora seria correcto evular expandir la paqueteria existente.
> 9. Debemos tambien considerar esto para que el sistema sea mucho más eficiente.

D23 (2026-12-19) — ADR-0023 (proveedor llmapi OpenAI-compatible + modelo deepseek-v4.1-flash-1214-economy; fallback content JSON si no hay tool_calls) y ADR-0024 (tabla de precios por 1M tokens: input 0.12, output 0.48, cache 0.002; mostrar tokens + USD en CLI/manifest/eval). T13/T14 abiertas.

D24 (2026-12-19) — T13+T14 cerrados (gentle-ai-worker; verificado por el parent): `internal/llm` ahora es un cliente OpenAI-compatible con `net/http` (base `https://api.llmapi.ai/v1`, override `LLM_BASE_URL`, key `LLM_API_KEY`, modelo default `deepseek-v4.1-flash-1214-economy`), function calling `submit_vm_spec` con fallback a `content` JSON estricto, scripts del brazo base por chat completions, `TokenUsage{TokensIn,TokensOut,CacheTokens}`, `pricing.go` (input 0.12 / output 0.48 / cache 0.002 USD por 1M; cache es subconjunto de prompt_tokens), `CostUSD`; CLI muestra tokens+USD (spec stderr, build, tabla eval); manifest con `usage` y `cost_usd`; SDK de Anthropic eliminado; README actualizado. `go test ./...`: 11 paquetes OK; vet/fmt limpios. Commit b0538aa.
