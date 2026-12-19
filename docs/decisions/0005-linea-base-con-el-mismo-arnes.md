# ADR-0005 — Línea base evaluada con el mismo arnés

**Estado:** aceptada · 2026-12-19

## Contexto

La línea base propuesta es *"el mismo LLM generando un script directamente, sin spec, tests ni reintentos"*.
Si se evalúa de forma distinta al brazo principal —el script "a ojo" contra la salida verificada de vmforge— la
comparación da a favor por definición. Es marketing, no evaluación: cualquier revisor lo marca.

## Decisión

La línea base se evalúa **con el mismo arnés**:

- el script que genera el LLM se ejecuta en una VM real;
- se le aplican los **mismos checks** y los mismos criterios que al brazo vmforge;
- la métrica es "fracción de prompts donde se produce una imagen **verificablemente correcta**".

## Consecuencias

- La tabla comparativa mide el aporte real (la verificación), no la retórica.
- Cuesta más trabajo que evaluar el script por inspección, y vale: es lo que sostiene el resultado del proyecto.
- La línea base comparte `internal/verify`, que es el núcleo de dominio; no es un "modo aparte".

## Alternativas descartadas

- **Revisar el script manualmente**: no comparable, subjetivo, no reproducible.
- **No incluir línea base**: se pierde el criterio de éxito del usuario (mejora demostrable frente a la línea base).
