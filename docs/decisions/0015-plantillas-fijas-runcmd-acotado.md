# ADR-0015 — Plantillas fijas del renderer: `runcmd` acotado

**Estado:** aceptada · 2026-12-19 · reemplaza sólo la cláusula «Cero `runcmd`» de ADR-0004

**Nota (V6, ADR-0026):** la parte de `ufw` por `runcmd` fue **reemplazada**: el firewall es ahora la acción
`firewall_apply` del intérprete fail-closed y `runcmd` tiene una única entrada fija. Motivo medido: un `runcmd` que
falla no detiene a los siguientes. Lo vigente de este ADR: ningún texto libre de la spec llega a un shell.

## Contexto

Verificado en la imagen cloud Ubuntu 24.04 (spike/check del 2026-12-19):

- `ufw` está instalado (`/usr/sbin/ufw`, `install ok installed`) y `ufw.service` está `enabled`.
- Pero `ENABLED=no` por defecto en `/etc/ufw/ufw.conf`; `/etc/default/ufw` trae `DEFAULT_INPUT_POLICY="DROP"`.
- cloud-init no tiene un módulo declarativo de firewall; configurar ufw exige comandos imperativos
  (`ufw default deny incoming`, `ufw allow 22/tcp`, `ufw --force enable`).

La propiedad de seguridad de ADR-0004 es: **ningún texto libre de la spec llega a un shell**. Los valores de
firewall son tipados: puerto entero 1..65535 y proto enum `tcp|udp`.

## Decisión

- El renderer puede emitir `runcmd` **sólo con plantillas fijas propias**; los parámetros admitidos son
  únicamente valores tipados y validados (puertos enteros, enums), nunca strings libres de la spec.
- El resto del user-data sigue declarativo: `packages:`, `users:` + `ssh_authorized_keys`, `disable_root`,
  `ssh_pwauth: false`.
- La regla se asegura con tests: ningún valor de texto libre de la spec puede aparecer en `runcmd`.

## Consecuencias

- El firewall se configura con los comandos fijos de ufw y sobrevive reboots (`ufw --force enable` deja
  `ENABLED=yes`).
- ADR-0004 sigue vigente en su núcleo (nada de texto libre en shell; validación de nombres); cambia sólo
  su cláusula de «cero `runcmd`».
- `internal/render` tiene tests que garantizan que `runcmd` contiene exclusivamente plantillas.

## Alternativas descartadas

- **`write_files` de `/etc/ufw/user.rules` y `ufw.conf`**: formato interno frágil entre versiones de ufw.
- **Módulo declarativo de firewall**: cloud-init no lo tiene.
- **Cero `runcmd` absoluto**: imposible configurar el firewall con las piezas actuales.
