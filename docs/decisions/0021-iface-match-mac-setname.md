# ADR-0021 — Nombre de interfaz: `match` por MAC de QEMU + `set-name`

**Estado:** aceptada · 2026-12-19

## Contexto

Primer boot real (smoke T11): Ubuntu renombra la NIC de QEMU de `eth0` a `ens3` (net.ifnames). El
network-config v2 generado apuntaba a `eth0`, que no existía: la VM se quedó sin DHCP y sin SSH hasta agotar
el timeout de readiness (120 s). El bug estaba oculto porque los tests de render sólo parseaban YAML.

## Decisión

Para las interfaces declaradas en la spec, el network-config v2 usa:

- `match: {macaddress: "52:54:00:12:34:56"}` (MAC por defecto de la NIC virtio de QEMU en user-net),
- `set-name: <nombre declarado>`.

En VMs de una sola interfaz el valor es siempre la MAC por defecto de QEMU. (Multi-interfaz queda para v2.)

## Consecuencias

- El nombre que declara la spec (`eth0`) es el que ve la VM y el que verifican los checks `net.<iface>.*`.
- El macaddress se documenta como contrato del runner (cualquier cambio de `-device virtio-net-pci`
  rompería el match → el smoke test lo detecta).

## Alternativas descartadas

- **Ignorar el nombre declarado y usar el que asigne el kernel**: rompe `net.<iface>.*` y la intención.
- **Fijar `-netdev` con MAC explícita por interfaz**: más robusto pero cambia el runner; queda para multi-NIC.
