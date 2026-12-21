# v2 — El universo de despliegues, roles y topologías

**Estado:** diseño **implementado** (v2) · actualizado 2026-12-20 · documento de estudio (ver ADR-0025…0033)

> **Qué quedó construido y qué no.** Implementado y verificado con VMs reales: catálogo de roles como datos, acciones
> tipadas con intérprete fijo, topologías multi-VM con redes aisladas, verificación por rol y entre nodos, planner
> del LLM y manifest v2. Roles disponibles: `node-exporter`, `docker-host`, `nginx-tls`, `prometheus`, `k3s-server`
> y `k3s-agent`. **No incluido:** `onos` (ONOS y OpenStack se usan abajo solo como *ejemplos ilustrativos* del
> diseño; el YAML de `onos-controller` de este documento es un boceto, no un rol existente) y la v3. La lista
> vigente de roles está en el README.

## 1. Por qué NO una lista de productos

ONOS y OpenStack son **ejemplos**, no el diseño. Si el diseño se escribe producto por producto, cada
producto nuevo exige código Go nuevo y el universo nunca crece. El diseño correcto separa **mecanismo**
(pocas piezas genéricas, escritas y revisadas una vez) de **contenido** (muchas recetas, que son datos).

Regla de oro, heredada de v1: **el LLM nunca ejecuta ni escribe comandos.** En v2 elige piezas de un
catálogo y rellena parámetros tipados.

## 2. Familias de despliegue (el universo)

| Familia | Ejemplos (no exhaustivo) | Forma | Viabilidad en este host* |
|---|---|---|---|
| **F1 Servicio único** | Nginx/Caddy/HAProxy, Postgres/MySQL/Redis/Mongo, RabbitMQ/NATS, Prometheus/Grafana, registry, WireGuard, DNS/DHCP, runner de CI | 1 nodo | Fácil |
| **F2 Clúster con roles** | k3s (server+agents), Docker Swarm, Nomad, Slurm (head+compute), Kafka, etcd, Elasticsearch, Postgres primary+replica, Spark/Hadoop, Ceph pequeño | N nodos, roles distintos | Viable con 3–5 nodos chicos |
| **F3 Red / SDN** | Controlador (ONOS, OpenDaylight, Ryu) + switches OVS, routers FRR/BIRD, firewall/NAT, VLANs, IDS Suricata, DMZ | N nodos + redes virtuales | Viable (nodos livianos) |
| **F4 Laboratorios de seguridad** | Máquinas aisladas con debilidades didácticas de catálogo cerrado | N nodos, red aislada | v3 (fuera de v1/v2 inicial) |
| **F5 Desarrollo y repos** | Toolchains, checkout de un repo pinneado, build y ejecución de una app | 1..N nodos | Depende del repo (ver ADR-0027) |
| **F6 Plataformas pesadas** | OpenStack (DevStack/multinodo), Proxmox-like, Ceph grande | muchos nodos, nested virt | **No práctico aquí** |

\* Host medido: 16 CPUs, 14 GB RAM (≈9 GB libres), nested virt sí, sin libvirt. Un OpenStack
(≥8–16 GB, 30–60 min de instalación) o un clúster de 6+ nodos de 2 GB **no entra**; el sistema debe
decirlo antes de construir (ADR-0029), no fallar a mitad.

## 3. Anatomía: cuatro piezas genéricas

1. **Role** (receta, dato YAML versionado en el repo): paquetes, fuentes, acciones de instalación,
   servicios, puertos que expone, qué *provee* y qué *requiere* de otros nodos, y los **checks** que aporta.
2. **Acciones tipadas** (conjunto cerrado, código revisado): `apt_install`, `fetch_archive` (URL + sha256),
   `git_checkout` (URL + commit SHA), `write_template` (plantilla fija + parámetros tipados),
   `systemd_enable`, `user_create`. Se escriben como **datos** (`actions.json`) y las ejecuta un **intérprete fijo y
   revisado** que falla cerrado (ADR-0026): el spike V2 mostró que un `runcmd` que falla NO detiene a los siguientes.
3. **Topology**: nodos (nombre, rol, `count`, recursos), redes virtuales (tipo, CIDR) y adjuntos.
   `count: 3` expande a `worker-1..3`. El orden de arranque sale de `requires/provides`.
4. **Source**: contenido externo **pinneado** (repo@SHA, archivo+sha256, repo apt con huella de clave).

Ejemplo ilustrativo (los valores concretos son de muestra, no versiones reales):

```yaml
# catalog/roles/onos-controller.yaml
role: onos-controller
version: 1
tier: curated
params:
  cluster_size: { type: int, min: 1, max: 7, default: 3 }
packages: [openjdk-17-jre-headless]
sources:
  - { id: onos, kind: archive, url: "https://…/onos-X.Y.Z.tar.gz", sha256: "<pinned>" }
actions:
  - { do: fetch_archive, source: onos, dest: /opt/onos }
  - { do: write_template, template: onos-cluster.json, dest: /opt/onos/config/cluster.json }
  - { do: systemd_enable, unit: onos }
expose: [ { port: 6653, proto: tcp, name: openflow }, { port: 8181, proto: tcp, name: gui } ]
provides: [onos-api]
checks:
  - { kind: systemd_active, unit: onos }
  - { kind: http_get, port: 8181, path: /onos/ui, expect: [200, 302] }
```

```yaml
# Topología que el LLM produce (tool use), solo referencia roles del catálogo
name: onos-lab
nodes:
  - { name: head,   role: onos-controller, resources: { cpus: 2, memory_mb: 4096, disk_gb: 20 } }
  - { name: switch, role: ovs-switch, count: 3, resources: { cpus: 1, memory_mb: 1024, disk_gb: 10 } }
networks:
  - { name: control, kind: isolated, cidr: 10.10.0.0/24 }
```

## 4. Qué hace el LLM, y qué no

- **Hace**: lee el prompt y un **resumen del catálogo** (roles + esquema de parámetros), y devuelve una
  Topology por function calling (`submit_topology`).
- **No hace**: inventar roles, escribir comandos o plantillas.
- **Si el catálogo no cubre el pedido**: debe llamar `report_unsupported` con el motivo y los roles más
  cercanos. Un "no sé hacer eso" honesto es mejor que una receta improvisada.
- Costo: el catálogo viaja en el prompt. Se mantiene como **prefijo estable** para aprovechar el caché de
  prompt del proveedor (tarifa `cache` 0.002/1M vs 0.12/1M de input, ver ADR-0024).

## 5. Niveles de confianza (cómo crece el universo)

| Tier | Quién lo escribe | Revisión | Manifest |
|---|---|---|---|
| T0 núcleo | proyecto (Go) | tests + smoke | — |
| T1 curado | proyecto (YAML en el repo) | revisión + smoke por rol, fuentes pinneadas | `tier: curated` |
| T2 local | el usuario (directorio propio) | ninguna del proyecto | `tier: local, untrusted` |

**El LLM nunca autora roles en tiempo de ejecución.** El universo crece por **autoría asistida fuera de
línea**: el LLM puede *redactar una receta candidata*, un humano la revisa, se pinnean las fuentes, se prueba
con un smoke y se agrega al catálogo. Así el universo escala sin abrir una puerta de ejecución arbitraria.

## 6. Verificación v2 (misma filosofía, más derivación)

El contrato de v1 no cambia: **checks derivados de la spec, observados en VMs reales.** Se agrega:

- Checks aportados por cada rol (tipos cerrados: `systemd_active`, `http_get`, `tcp_listen`, `file_sha256`…).
- **Cross-node**: `reach(from, to, port)` ejecutado *desde* un nodo hacia otro por la red virtual.
- Checks de clúster definidos por el rol con plantilla fija (p. ej. "N miembros unidos").
- El manifest pasa a ser **por topología** (lista de nodos + hashes + checks por nodo).

## 7. Redes entre VMs sin privilegios (hallazgo del host)

`tap`/`bridge` requieren `CAP_NET_ADMIN` y no hay libvirt/OVS. QEMU 11 ofrece `socket`, `stream`, `dgram`,
`hubport` y `passt`. Hay dos caminos candidatos para un segmento L2 con >2 nodos:
(a) `socket` multicast; (b) un **conmutador L2 de usuario escrito en Go** al que se conectan los nodos
por `stream`/`dgram`. Se decide con un **spike** (ADR-0028), igual que hicimos con la semilla en v1.
Cada nodo conserva además su NIC `user` con `hostfwd` para que el arnés entre por SSH.

## 8. Presupuesto de recursos

La política de v1 limita una VM (8 CPUs / 16 GB / 100 GB). En v2 hay que limitar la **suma** de la topología
y compararla con lo que el host tiene libre (`MemAvailable`, CPUs). Si no entra, se rechaza **antes** de
bootear (ADR-0029), con un mensaje que diga cuánto falta.

## 9. Preguntas abiertas (necesitan tu decisión)

1. **Recetas**: ¿catálogo fijo y revisado (recomendado) o que el LLM las componga libremente?
2. **Repositorios**: ¿se permite ejecutar código del repo *dentro de la VM* (con consentimiento explícito
   y marca `untrusted_code` en el manifest), o solo se copia el repo pinneado y se instala con un rol curado?
