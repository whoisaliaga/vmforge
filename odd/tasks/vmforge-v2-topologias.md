# vmforge — v2: catálogo de roles, topologías multi-VM y fuentes pinneadas

Objetivo: ampliar vmforge de «una VM por spec» a un universo de despliegues (servicios, clústeres con roles, redes/SDN, repos pinneados) sin romper la frontera «el LLM no ejecuta nada».
Branch: `feat/vmforge-v2-topologias` (a crear al primer cambio de código; hoy diseño en `feat/vmforge-v1`) · Delivery: `ask-on-risk` · Test runner: `go test ./...`
Diseño: `docs/v2-universo-y-roles.md` · ADRs 0025–0031 (**propuestas**, 0025 y 0027 esperan decisión del usuario).

## Specs

S1 — Universo amplio (L1, verbatim): «no quiero que te limites a Onos y OpenStack, me entiendes? Debemos considerar un universo un poco más amplio.»

S2 — Casos que el usuario nombró (v1 L5.3, verbatim): «supongamos que un usuario solicita quiero una imagen de VM de headnode de Onos y de workers tambien para Onos ,hablando de SDN, o de Openstack. Tambien si el usuario indica que quiere desplegar cierto repositorio?. Debemos considerarlo.»

S3 — Verificación para las nuevas especificaciones (v1 L5.4, verbatim): «Entiendo que tenemos un mejor verificación que el modelo digital, pero para las nuevas especificaciones, cómo cambia?»

S4 — Orden aceptado por el usuario (L1, verbatim): «Si acepto ese orden» — el orden es: (1) catálogo + roles + topologías multi-VM como diseño y ADR; (2) medición de eficiencia con la API real; (3) TUI estilo opencode; (4) SQLite y catálogo de paquetes al final.

S5 — Se heredan de v1: S3.1 «El LLM no ejecuta nada. Solo rellena una especificación tipada y validada.»; S5 «Sin comandos arbitrarios ni scripts libres en la spec.»; ADR-0005 (línea base con el mismo arnés); ADR-0012 (verificación sin privilegios, por comportamiento).

A1 — [Assumption] El catálogo de roles es un conjunto de recetas YAML versionadas y revisadas; el LLM no las autora en tiempo de ejecución (ADR-0025, pendiente de confirmación).
A2 — [Assumption] Acciones de instalación = conjunto cerrado y tipado, escrito como datos y ejecutado por un intérprete fijo que falla cerrado (ADR-0026, validado por el spike V2; la idea inicial de compilar a `runcmd` fue descartada con evidencia).
A3 — [Assumption] Todo contenido externo se pinnea (commit SHA completo / sha256 / huella de clave) y pasa allowlist de hosts (ADR-0027).
A4 — [Assumption] Redes multi-VM sin root: repetidor L2 en Go sobre `dgram` de QEMU en loopback (decidido por el spike V1, ADR-0028); multicast descartado.
A5 — [Assumption] La política valida la suma de recursos contra el host antes de bootear (ADR-0029).
A6 — [Assumption] La verificación suma checks aportados por rol y checks entre nodos, mismo arnés para ambos brazos (ADR-0030).
A7 — [Assumption] El LLM recibe un resumen estable del catálogo y puede responder `report_unsupported` (ADR-0031).
A8 — [Assumption] Plataformas pesadas (OpenStack completo) quedan fuera del alcance práctico de este host (14 GB RAM, ≈9 libres); se declara y se rechaza antes de construir, no se promete.

## Tasks

- V1 — Spike de red multi-VM sin root: 2–3 VMs en un segmento L2 (mcast vs conmutador Go por stream/dgram), ping entre ellas, MAC fija por NIC. Resultado: elegir mecanismo y cerrar ADR-0028. Linked: S1, A4. Route: inline. Status: done (evidencia D5; ADR-0028 aceptada).
- V2 — Spike de instalación por acciones tipadas en 1 VM (`fetch_archive` con sha256 + `write_template` + `systemd_enable`) y medir tiempos. Linked: S2, A2. Route: inline. Status: done (evidencia D6; ADR-0026 reescrita y aceptada).
- V3 — Confirmar con el usuario ADR-0025 y ADR-0027. Linked: S1, S2, A1, A3. Route: parent. Status: done (evidencia D4; ADR-0025 y ADR-0027 aceptadas; 0026/0029/0030/0031 se aceptan al implementarse, 0028 tras V1).
- V4 — `docs/verification.md` v2: checks por rol y cross-node, manifest por topología. Linked: S3, A6. Route: inline. Status: done (evidencia D8; §8 de docs/verification.md; ADR-0030 se acepta al implementar V8).
- V5 — `internal/catalog` (cargador/validador de roles, tiers, params tipados) y `internal/topology` (tipos, expansión `count`, validación, presupuesto de recursos). Linked: S1, A1, A5. Route: worker. Status: done (evidencia D9; commit 4a57479).
- V6 — Intérprete `vmforge-actions` embebido (fail-closed, marcadores ok/failed) + renderer v2 que escribe `actions.json`/`write_files`; `WaitReady` con marcador (ADR-0002 nota); migrar `ufw` de ADR-0015 al intérprete; tests de no-fuga de texto libre. Linked: S5, A2, A3. Route: worker. Status: in_progress.
- V7 — Runner multi-VM + `Network` (backend elegido en V1), orden de arranque desde provides/requires. Linked: A4. Route: worker. Status: pending.
- V8 — Verify v2 (checks por rol, `reach` cross-node) y pipeline/manifest por topología; `vmforge verify` offline para topologías. Linked: S3, A6. Route: worker. Status: pending.
- V9 — LLM: `submit_topology` + `report_unsupported`, prefijo estable del catálogo, métricas de costo (ADR-0024). Linked: A7. Route: worker. Status: pending.
- V10 — Primeros roles T1 con smoke por rol (propuesta inicial, a confirmar; incluir un rol **web con TLS** — nginx en 443 con certificado autofirmado — para que el ejemplo de S1 de v1 pase, ver D7): web/proxy, base de datos con réplica, k3s server+agents, controlador SDN + switches OVS, router FRR, despliegue de repo pinneado. Linked: S1, S2. Route: worker por rol. Status: pending.
- V11 — Suite de evaluación v2 (topologías de referencia) y medición con la API real. Linked: S3, ADR-0019. Route: worker. Status: pending.

## Log

L1 (2026-12-19) — Mensaje del usuario (verbatim): «Si acepto ese orden, pero no quiero que te limites a Onos y OpenStack, me entiendes? Debemos considerar un universo un poco más amplio. Además indicame cómo debo escribir el arhivo .env para yo crearlo yo mismo. Retoma donde nos quedamos.»

L2 (2026-12-19) — Contexto previo del usuario relevante (ver `odd/tasks/vmforge-v1.md`, L5 items 3–9): ONOS headnode/workers, OpenStack, despliegue de repositorio, UI estilo opencode, base de datos, ampliar paquetería, eficiencia.

D1 (2026-12-19) — Medición del host para el diseño: QEMU 11.0.3 con netdev `socket, stream, dgram, hubport, passt, user, tap, bridge`; sin libvirt/OVS/brctl; `/dev/net/tun` presente pero tap/bridge exigen CAP_NET_ADMIN; nested virt: sí; 16 CPUs; 14 GB RAM (≈9 libres). → ADR-0028 (redes sin root) y ADR-0029 (presupuesto).

D2 (2026-12-19) — Hallazgo de seguridad: el código no lee `.env` (solo variables de entorno) y `.gitignore` no lo ignoraba. Se agregan reglas `.env` y `.env.*` a `.gitignore`. La política de seguridad del entorno bloqueó crear la plantilla de variables en un archivo sensible; la plantilla se entrega por chat y queda pendiente decidir (a) un cargador de entorno propio o (b) `source` manual.

D9 (2026-12-19) — V5 cerrado (gentle-ai-worker; verificado por el parent: `go test ./... -count=1` 13 paquetes OK, vet y gofmt limpios). `internal/catalog` (carga estricta desde `embed.FS`, solo tier `curated`, params tipados con `Resolve`, allowlist de hosts de fuentes, `Summary()` determinista como prefijo estable, rol real `node-exporter` con los valores medidos en V2), `internal/topology` (parse estricto, `Validate` contra el catálogo, `Expand` con IPs y MACs deterministas, `BootOrder` por olas, detección de ciclos y `requires` sin proveedor), `internal/policy/topology.go` (`Host`, `ReadHost`, `CheckTopology` con mensajes requerido-vs-disponible; `Check` de una VM sin cambios) y `spec.ValidDNSLabel`. Supuestos del worker aceptados: IPs estáticas desde `base+10`; MAC `52:54:00:aa:XX:YY` (índice global de 16 bits; compatible con `52:54:00:aa:00:0N` del spike y la NIC de gestión `52:54:00:12:34:56` intacta). Defecto de MI handoff corregido con test RED→GREEN: se permitían prefijos /16–/29 pero un /29 (8 direcciones) no puede alojar `base+10`, así que validaba y luego fallaba al expandir; el máximo ahora es /28. Tamaño del slice: 3098 líneas (≈1680 código + 1418 tests), por encima de la heurística de ~400: dos paquetes dependientes con validación estricta; frontera de slice = commit 4a57479. Pendiente heredado: el cuerpo de la plantilla `node-exporter.service` es V6; `cluster_members` rechaza campos extra hasta que V8 los defina; conectar `ExpandedNode` → `NodeResources` es V7/V8.

D8 (2026-12-19) — V4 cerrado (documentación, sin código): `docs/verification.md` §8 — tabla de derivación Topology/roles → checks (IDs con prefijo de nodo solo en topologías; v1 sin cambios), `reach` entre nodos (TCP), readiness con marcador de acciones, definición de «verificada» para topologías (nodo no listo = fallo de build), manifest `version: 2`, `verify` offline de topologías y límites honestos. Pregunta abierta para V11: forma de la línea base multi-VM. Respuesta a la pregunta del usuario «cuándo se completa y se prueba»: se trabaja en orden V5→V11 y la prueba real con la API (LLM_API_KEY) la corre el usuario desde su shell.

D7 (2026-12-19) — Validación del .env del usuario y builds reales de v1 (CLI + `VMFORGE_CACHE_DIR`). (a) La CLI NO leía `VMFORGE_CACHE_DIR` (solo tests/Makefile): se corrigió con test RED→GREEN (commit b833c39); confirmado de punta a punta: la caché por defecto `~/.cache/vmforge` no se creó. (b) Primer build real con `packages:` (nginx 1.24.0-2ubuntu7.23 instalado por apt): `nginx` + allow 22/80 → **verified: true, 16/16 checks**, 53 s (boot 44 s, verify 5,3 s). (c) `nginx` + allow 22/443 → **verified: false, 14/16**: fallan `port.tcp/443.listen` (nginx por defecto no escucha 443) y `port.undeclared` (escucha tcp/80). Es decir, el prompt de ejemplo de S1 de v1 («Nginx, Docker, … firewall que solo permita 22 y 443») **no puede pasar la verificación en v1**: la spec cerrada no puede configurar TLS. El bucle de corrección gastaría sus intentos en un fallo que ningún cambio de spec arregla. Implicaciones: rol T1 web+TLS (V10) y detectar en el bucle los fallos «no corregibles por spec» para no gastar tokens. (d) La API real (`LLM_API_KEY`) no se probó: el proceso del agente no hereda las variables del shell del usuario; el endpoint respondió HTTP 401 sin clave (vivo y autenticado). (e) Error propio: un `gofmt` en paralelo con un `Edit` leyó el archivo vacío; falso positivo, archivo íntegro.

D6 (2026-12-19) — V2 cerrado (spike de acciones, código descartable en /tmp; artefacto real node_exporter 1.8.2, 10,7 MB, sha256 6809dd0b…). Medido en 2 VMs (A hash correcto, B hash alterado): (Q1) un `runcmd` que falla NO detiene a los siguientes; (Q2) `boot-finished` aparece aunque la instalación falle (B: `cloud-init status: error`, A: `degraded` por un fallo deliberado); (Q3) el intérprete Python falla cerrado: B sin `/opt/node_exporter`, servicio inactive, `actions.failed` con el motivo; A: hash verificado, extraído, servicio active, `:9100/metrics` responde; listas a ~24,7 s. También: la VM tiene salida a Internet por red `user`; `/var/log/cloud-init-output.log` no es legible sin privilegios (el motivo se expone por marcador). Decisiones: ADR-0026 reescrita (intérprete fijo, no runcmd por acción), nota en ADR-0002 (readiness con marcador), nota en ADR-0027 (la integridad la da el pin; la allowlist solo valida la URL inicial).

D5 (2026-12-19) — V1 cerrado (spike de red, código descartable en /tmp): 3 VMs en L2 10.10.0.0/24 sin root. Multicast: 0% pérdida, RTT 0,47–0,75 ms, listas en 22,7–24,1 s, pero se une al grupo en la interfaz física `wlp0s20f3` (no en `lo`) → fuga a la LAN. Repetidor Go + `dgram` loopback: 0% pérdida, RTT 0,68–1,10 ms, listas en 24,3–25,7 s, aislado en loopback. Decisión: repetidor Go (ADR-0028 aceptada). Nota: la base cacheada en /tmp se había borrado; se re-descargó con SHA-256 igual al pin (8b30889c…). Spike con semilla HTTP + runcmd; el camino de producción (seed ISO + network-config por MAC) se confirma en V7.

D4 (2026-12-19) — Decisiones del usuario (verbatim de las opciones elegidas): ADR-0025 → «Catálogo fijo y revisado (recomendado)» (tiers T0/T1; T2 local fuera de v2); ADR-0027 → «Solo copiar e instalar con rol curado (recomendado)» (modo B descartado en v2). ADR-0025 y ADR-0027 pasan a aceptadas; el resto sigue como propuesta hasta implementarse.

D3 (2026-12-19) — Diseño v2 escrito como propuesta: `docs/v2-universo-y-roles.md` y ADR-0025…0031. Pendiente: decisiones de producto (recetas fijas vs LLM libre; modo B de repos).
