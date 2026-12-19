# ADR-0028 — Redes multi-VM sin privilegios: repetidor L2 en Go sobre `dgram` de QEMU

**Estado:** aceptada · 2026-12-19 · evidencia: spike V1 · reemplaza el supuesto «redes libvirt» de S8
(S8 es el texto del usuario; la sustitución está documentada y se puede revertir con un ADR nuevo)

## Contexto

S8 menciona «topologías multi-VM con redes libvirt». Medido en este host (2026-12-19): no hay `virsh`,
`libvirtd`, `ovs-vsctl` ni `brctl`; `/dev/net/tun` existe pero crear `tap`/`bridge` exige `CAP_NET_ADMIN`.
QEMU 11.0.3 expone los backends `socket`, `stream`, `dgram`, `hubport`, `passt`, `user`, `tap`, `bridge`.
La v1 es 100 % sin privilegios; mantenerlo es un valor del producto.

## Evidencia (spike V1: 3 VMs de 1 GB, base Ubuntu 24.04 pinneada, KVM)

Cada VM tiene una NIC `user` con `hostfwd` (SSH del arnés) y una segunda NIC en un segmento L2 `10.10.0.0/24`.

| Mecanismo | Pérdida (ping 4×, 3 pares) | RTT medio | VMs listas (paralelo) | Aislamiento |
|---|---|---|---|---|
| `socket,mcast=230.0.0.1:5555` | 0 % | 0,47–0,75 ms | 22,7 / 23,5 / 24,1 s | **Se une al grupo en la interfaz física** (`wlp0s20f3`), no en `lo` |
| Repetidor Go + `dgram` (loopback) | 0 % | 0,68–1,10 ms | 24,3 / 25,0 / 25,7 s | Solo loopback del host |

Verificación del aislamiento: con una instancia de QEMU activa, `ip maddr show dev wlp0s20f3` muestra
`230.0.0.1` y `ip maddr show dev lo` no. Es decir, el multicast se mueve por la red física.

Notas del spike: la NIC de topología necesita MAC fija por interfaz (`52:54:00:aa:00:0N`) y la de gestión la
MAC fija de ADR-0021; con esa NIC configurada por MAC la IP estática se aplicó bien.

## Decisión

- Las redes de una topología se implementan con un **repetidor L2 de usuario escrito en Go** (un proceso por
  red virtual, vive dentro de vmforge) al que cada VM se conecta con `-netdev dgram` sobre `127.0.0.1`.
- **El multicast queda descartado**: filtra frames del laboratorio a la LAN física, depende de que la
  interfaz de red esté activa y las topologías paralelas compartirían el grupo.
- Detrás de una interfaz `Network` en `internal/runner`, para poder sumar backends (libvirt, passt) más adelante.
- Cada nodo conserva su NIC `user` con `hostfwd` para el SSH del arnés; las NIC de topología son adicionales.
- El repetidor del spike inunda todas las salidas (sin tabla MAC). En V7 se implementa con **aprendizaje de
  MAC** y puertos UDP asignados dinámicamente para que varias topologías convivan.

## Consecuencias

- Sin sudo ni demonios, y las redes del laboratorio no salen del host: sigue siendo «clonar y ejecutar».
- Costo: un salto en espacio de usuario (RTT ≈ +0,2–0,4 ms respecto al multicast, medido) y sin offloads.
  Suficiente para laboratorios; no para medir rendimiento de red.
- vmforge pasa a mantener un componente de red propio, con tests unitarios (frames de prueba) y el smoke.
- **Confirmado en V7 (VM real, 3 nodos, 6 pares con 0 % de pérdida):** la IP estática de la NIC de topología se
  aplica con `network-config` por `match.macaddress` + `set-name` en el seed ISO. La reserva de puertos UDP
  locales funcionó sin colisiones; los sockets UNIX para `dgram` no fueron necesarios (siguen siendo una opción si
  la carrera de reserva diera problemas).

## Alternativas descartadas

- **`socket` multicast**: funciona, pero se une a la interfaz física (fuga a la LAN) y depende de ella.
- **libvirt como requisito**: dependencia pesada, requiere permisos y no está instalada.
- **tap/bridge**: requieren root.
- **`stream` punto a punto**: solo conecta dos extremos; un segmento con N nodos necesitaría igualmente un hub.
