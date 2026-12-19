# ADR-0018 — Bucle de corrección: 3 intentos totales

**Estado:** aceptada · 2026-12-19

## Contexto

La spec del usuario pide en §9 «hasta 3 intentos» y en el diagrama «máx. 3 reintentos» (frases distintas).
Además A6 fijó: validación seca previa, cap de 3, reconstruir sólo si la spec cambió. Cada intento que llega a
build cuesta un boot de VM (~13 s de readiness más build); el intento se puede gastar en vano si ni siquiera
pasa el esquema.

## Decisión

- **Máximo 3 intentos totales por prompt**: 1 generación inicial + hasta 2 reintentos.
- Antes de cada `RunBuild` se corre **validación seca** (esquema + política). Si falla: se retroalimenta al LLM
  con los mensajes de error, **sin bootear VM**, y ese intento cuenta.
- El informe de fallo de verificación es estructurado: por cada check fallido `id`, `expected`, `observed`.
- **Sólo se reconstruye si la spec cambió** respecto del último build (si el LLM repite la misma spec que falló,
  no hay nuevo boot: se corta con fallo).
- `manifest.Retries` registra los reintentos consumidos (intentos − 1).

## Consecuencias

- Costo acotado: 3 builds como máximo; los rechazos de esquema/política no gastan boot.
- La ambigüedad «3 intentos» vs «3 reintentos» queda resuelta por escrito (3 totales, conservador en costo).
- Si el usuario quiere 4 intentos (1 + 3 reintentos), es un cambio de una constante documentado en este ADR.

## Alternativas descartadas

- **1 inicial + 3 reintentos = 4 builds**: más costoso; la lectura «3 intentos» es directa.
- **Sin validación seca**: gasta un boot por cada spec mal formada.
