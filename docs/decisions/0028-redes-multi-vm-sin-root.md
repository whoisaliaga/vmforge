# ADR-0028 — Redes multi-VM sin privilegios con backends nativos de QEMU

**Estado:** propuesta · 2026-12-19 · reemplaza el supuesto «redes libvirt» de S8 (decisión del usuario sobre su propia spec)

## Contexto

S8 menciona «topologías multi-VM con redes libvirt». Medido en este host (2026-12-19): no hay `virsh`,
`libvirtd`, `ovs-vsctl` ni `brctl`; `/dev/net/tun` existe pero crear `tap`/`bridge` exige `CAP_NET_ADMIN`.
QEMU 11.0.3 expone los backends `socket`, `stream`, `dgram`, `hubport`, `passt`, `user`, `tap`, `bridge`.
La v1 es 100 % sin privilegios; mantenerlo es un valor del producto.

## Decisión (condicionada a un spike)

- Las redes de una topología se implementan con **backends de QEMU sin privilegios**, detrás de una interfaz
  `Network` en `internal/runner` (para poder agregar otro backend).
- Candidatos para un segmento L2 con más de 2 nodos: (a) `-netdev socket,mcast=…` (multicast) o (b) un
  **conmutador L2 de usuario en Go** al que los nodos se conectan por `stream`/`dgram`. El spike mide ambos y
  elige (lo mismo que hicimos con la semilla en ADR-0011).
- Cada nodo conserva una NIC `user` con `hostfwd` para SSH del arnés; las NIC de topología son adicionales.
- libvirt queda como backend **opcional futuro**, no requisito.

## Consecuencias

- Sin sudo ni demonios: sigue siendo «clonar y ejecutar».
- Límite aceptado: sin offloads de red del kernel; suficiente para laboratorios.
- Hay que fijar MAC por NIC explícitamente (ver ADR-0021, que hoy asume una sola NIC).

## Alternativas descartadas

- **libvirt como requisito**: dependencia pesada, requiere permisos y no está instalada.
- **tap/bridge**: requieren root.
