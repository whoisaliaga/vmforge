# ADR-0007 — Bucle de corrección acotado

**Estado:** aceptada · 2026-12-19

## Contexto

Cada reintento del bucle de corrección cuesta un **build + boot de VM**: minutos reales por intento.
Con 3 reintentos y 40 prompts de evaluación, el orden de magnitud es de horas de ejecución. Además, reintentar
cuando la spec es estructuralmente inválida (no pasa esquema o política) es gasto puro: no hace falta bootear
para saber que el render no se puede hacer.

## Decisión

- Antes de cualquier rebuild se corre una **validación seca**: esquema + política + render.
- Se reconstruye **sólo si la spec cambió**.
- Cap de **3 reintentos** por prompt, explícito en la spec y en el manifest.
- El informe de fallo es estructurado: **qué se esperaba vs qué se observó** por cada check.

## Consecuencias

- El bucle gasta tiempo real sólo cuando hay algo nuevo que probar en una VM.
- El costo de la evaluación es acotable (se mide: tiempo total y coste de API son métricas del propio eval).
- El cap de 3 viene de la spec del usuario y queda registrado.

## Alternativas descartadas

- **Reintentar ante cualquier fallo**: desperdicia VM boots y minutos.
- **Sin cap**: costo sin cota, un build colgado puede consumir todo el presupuesto.
