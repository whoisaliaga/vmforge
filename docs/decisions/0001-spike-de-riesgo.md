# ADR-0001 — Spike de riesgo primero; contrato antes que código

**Estado:** aceptada · 2026-12-19

## Contexto

La hoja de ruta original estaba ordenada por capas de código (esqueleto → LLM → build → verificación → evaluación).
Ese orden construye paquetes sobre supuestos que todavía no se midieron. Los supuestos más peligrosos no están
en el lado del LLM (que es reemplazable) sino en el ciclo de vida de la VM:

- ¿cuándo está **realmente** lista una VM booteada con cloud-init?
- ¿qué puertos escucha una imagen Ubuntu *stock* por defecto?
- ¿cómo se genera la semilla de cloud-init sin depender de una herramienta ausente en el host?
- ¿cuánto tarda un boot real (y por lo tanto, cuánto cuesta el bucle de corrección)?

## Decisión

Reordenar por **riesgo**, no por capas:

- **Fase 0 — spike de boot**: experimento descartable que mide readiness, puertos stock y método de semilla.
- **Fase 1 — contrato de verificación** (`docs/verification.md`): qué significa "imagen verificada", escrito con datos reales.
- **Fase 2 — corte vertical sin LLM**: spec hardcodeada → render → build → boot → checks → manifest.
- **Fase 3 — LLM + bucle de corrección**.
- **Fase 4 — evaluación y línea base**.
- **Fase 5 — pulido y portafolio**.

El spike no escribe código productivo (`internal/` se toca recién en la Fase 2).

## Consecuencias

- Los errores de supuesto se descubren en horas, no después de haber escrito 8 paquetes.
- Cada paquete de `internal/` nace con la forma final.
- El LLM (parte commodity) queda para después; lo primero es el contrato y el motor de verificación, que es el diferencial.
- Costo asumido: la primera funcionalidad visible (`vmforge spec`) tarda más en aparecer.

## Alternativas descartadas

- **Orden original** (esqueleto primero): habría creado `internal/build` sobre un método de semilla que no funciona
  (ver ADR de semilla). Corregirlo después cuesta más.
- **Construir todo en horizontal por paquetes**: no prueba que las piezas interactúen hasta el final.
