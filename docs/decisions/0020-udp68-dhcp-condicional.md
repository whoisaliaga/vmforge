# ADR-0020 — Listener DHCP (`udp/68`) permitido sólo si la spec declara DHCP

**Estado:** aceptada · 2026-12-19

## Contexto

Primer boot real del pipeline (smoke T11): con `network.interfaces: [{name: eth0, mode: dhcp}]`,
`systemd-networkd` escucha `udp/68` en dirección no-loopback (cliente DHCP) y el check `port.undeclared`
fallaba en toda VM con DHCP, que es el caso común.

## Decisión

`udp/68` se tolera en el check de listeners **sólo cuando la spec declara al menos una interfaz `dhcp`**.
Si la spec no declara DHCP, `udp/68` sigue siendo un listener no declarado (fallo). La allowlist base medida
(ADR-0014) no cambia: esto es una **derivación condicional de la spec**, no una entrada fija.

## Consecuencias

- Sin falsos positivos en la configuración por defecto (DHCP).
- Sin DHCP (todo estático) el check sigue estricto.
- La regla se documenta en `docs/verification.md` §3 (allowlist base + derivada).

## Alternativas descartadas

- **Agregar `udp/68` a la allowlist base siempre**: flexibiliza de más (un DHCP client no pedido pasaría).
- **Ignorar todo UDP**: pierde la detección de listeners no declarados.
