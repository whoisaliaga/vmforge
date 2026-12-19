# ADR-0019 — Evaluación: suite con spec de referencia, ambos brazos bajo el mismo contrato

**Estado:** aceptada · 2026-12-19

## Contexto

S10 pide una suite de 30–50 prompts, métricas y una línea base «el mismo LLM generando un script directamente,
sin spec, tests ni reintentos», con «el resultado es una tabla comparativa que respalda el aporte». Para que la
comparación sea honesta (ADR-0005), la «intención» de cada prompt tiene que ser **ejecutable**: el brazo base no
produce spec, así que hace falta una spec de referencia contra la cual verificar a ambos brazos.

## Decisión

- Cada prompt de la suite es un archivo `prompts/NN-<slug>.yaml` con:
  - `prompt:` el texto que escribe el usuario (español),
  - `spec:` la VMSpec de referencia (intención operacionalizada; debe pasar `spec.Validate` + política).
  - NN = orden y dificultad creciente (30 archivos).
- **Ambos brazos** se verifican con el mismo contrato (`internal/verify`) derivado de la spec de referencia.
- **Brazo vmforge**: `pipeline.RunPrompt` (LLM → spec → validación seca → build → verify, máximo 3 intentos,
  ADR-0018). Éxito = el loop termina verificado.
- **Brazo base**: el mismo LLM genera un script bash directo (sin spec, sin tests, sin reintentos); el arnés lo
  ejecuta en una VM base con un usuario de verificación root-capaz temporal y luego aplica los **mismos checks**
  de la spec de referencia. Éxito = todos los checks pasan.
- Métricas por brazo: éxito al primer intento, éxito total, media de reintentos, tiempo total, tokens/coste de
  API y violaciones de política bloqueadas. Salida: tabla comparativa (markdown) + JSON.

## Consecuencias

- La tabla resiste revisión: mismo contrato de verificación, misma suite, mismo LLM.
- El brazo base necesita un usuario privilegiado temporal sólo en su VM (el script arbitrario lo requiere);
  el brazo vmforge mantiene ADR-0012.
- Ejecutar la suite completa necesita API de Anthropic y ~40 boots de VM; los tests unitarios usan brazos falsos.

## Alternativas descartadas

- **Verificar el brazo base «a ojo»**: no comparable ni reproducible (ADR-0005).
- **Verificar el brazo base contra la spec que genera vmforge**: no evalúa la intención del prompt.
