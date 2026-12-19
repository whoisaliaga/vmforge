# ADR-0003 — Semántica de verificación de puertos

**Estado:** aceptada · 2026-12-19

## Contexto

La spec de verificación original dice: *"Puertos declarados escuchan, y los no declarados no."*

En una imagen Ubuntu *stock* hay sockets a la escucha que nadie pidió: `systemd-resolved` (53), servicios de
cloud-init, snapd, etc. Si el verificador afirma "no escucha nada más" contra una lista blanca vacía, **falla casi
siempre** por servicios del propio sistema. El bucle de corrección entonces quema sus 3 reintentos contra ruido,
no contra defectos reales, y el enfoque parece roto.

## Decisión

Dos clases de check, con semántica distinta:

1. **Declarado → debe estar.** Cada puerto/servicio/usuario/regla de la spec genera una comprobación positiva.
2. **No declarado → solo contra una allowlist base configurable.** Los puertos del sistema esperados viven en un
   baseline (medido en el spike, versionado en el manifest). Un puerto no declarado que *no* está en la allowlist
   es un hallazgo; "no hay nada más escuchando" a secas no se afirma.

## Consecuencias

- Los checks son deterministas y justos: no convierten servicios del sistema en falsos positivos.
- La allowlist base es parte del **contrato de verificación** (`docs/verification.md`) y queda registrada en el manifest.
- El baseline es datos, no código enterrado: se puede comparar entre versiones de imagen base.

## Alternativas descartadas

- **Lista negra de puertos prohibidos**: frágil, hay que mantenerla y siempre queda vieja.
- **Lista blanca vacía**: falla siempre en imagen stock (ver Contexto).
- **Ignorar los puertos no declarados**: pierde uno de los checks pedidos por el usuario.
