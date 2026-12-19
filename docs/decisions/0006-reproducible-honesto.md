# ADR-0006 — "Reproducible" = auditable y re-ejecutable

**Estado:** aceptada · 2026-12-19

## Contexto

Dos builds de la misma spec **no** producen el mismo qcow2 byte a byte: cambian timestamps, versiones de paquetes
que derivan del mirror, y metadatos de ext4. Prometer "reproducible" en sentido bit-a-bit sería falso.

## Decisión

El manifest y la documentación hablan de **auditable y re-ejecutable**, no bit-idéntico. El `manifest.json` registra:

- prompt original y spec final
- versión del modelo
- hash SHA-256 de la imagen base y de la resultante
- versiones de paquetes instaladas
- resultados de cada test
- número de reintentos y tiempos

`vmforge verify <imagen>` re-ejecuta los checks contra el manifest **sin volver a llamar al LLM**;
`vmforge manifest <imagen>` muestra el reporte de auditoría.

## Consecuencias

- Se promete lo que se cumple: reconstruir la imagen con la misma spec y verificar el resultado.
- `verify` offline sin LLM es baratísimo y es un diferencial real frente a "pedirle un script al modelo".
- El README evita una crítica previsible de cualquier evaluador técnico.

## Alternativas descartadas

- **Prometer reproducibilidad bit-a-bit** (source de repro-build): falso hoy; costosísimo de conseguir.
- **No registrar hashes ni versiones**: rompe la auditabilidad, que es el objetivo.
