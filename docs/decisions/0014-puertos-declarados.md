# ADR-0014 — "Puerto declarado" = `firewall.allow`; allowlist base medida

**Estado:** aceptada · 2026-12-19

## Contexto

La VMSpec no tiene un campo "puertos escuchando": la única declaración de puertos es `firewall.allow` (S4).
La imagen stock de Ubuntu escucha, sin que nadie lo pida, `53` (systemd-resolved) y `22` (sshd) — medido en el
spike T1. Tomar S6 ("Puertos declarados escuchan, y los no declarados no") al pie de la letra produce falsos
positivos contra servicios del sistema (ADR-0003).

## Decisión

- **Declarado** = entrada de `firewall.allow`. Debe (a) estar escuchando en dirección no-loopback y
  (b) ser alcanzable desde el host. Exponer un puerto sin nada que lo sirva es un fallo.
- **Loopback se ignora** en el check de "no declarados" (sockets en `127.0.0.0/8` o `::1`).
- **Allowlist base** medida en el spike T1 (Ubuntu 24.04 cloud + cloud-init 26.2), como datos versionados
  y registrados en el manifest:

  ```
  tcp/22   any       sshd (0.0.0.0, [::])
  tcp/53   loopback  systemd-resolved (127.0.0.53, 127.0.0.54)
  udp/53   loopback  systemd-resolved
  ```

  Un listener no-loopback fuera de declarados ∪ allowlist base es un fallo.

## Consecuencias

- El contrato de verificación (docs/verification.md) recoge esta semántica sin ambigüedad.
- Declarar `443` obliga a que algo escuche `443`: el bucle de corrección puede ajustar la spec o fallar
  honestamente en los 3 intentos (ADR-0007).
- La allowlist base es un dato del manifest; compare entre versiones de imagen base.

## Alternativas descartadas

- **Agregar un campo `ports` a la VMSpec**: no estaba en la spec del usuario; se puede evaluar más adelante.
- **Lista blanca vacía**: falla siempre en imagen stock (ADR-0003).
- **Ignorar los puertos no declarados**: se pierde S6.
