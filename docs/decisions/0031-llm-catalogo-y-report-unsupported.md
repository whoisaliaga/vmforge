# ADR-0031 — LLM: catálogo en el prompt, `submit_topology` y `report_unsupported`

**Estado:** propuesta · 2026-12-19 · extiende ADR-0009/0023

## Contexto

Con un catálogo ancho, el LLM debe elegir roles, no inventarlos. Además el catálogo viaja en cada llamada y
cuesta tokens: con los precios de ADR-0024 (input 0.12, cache 0.002 USD/1M) un prefijo estable cacheado es
60 veces más barato que repetirlo como input normal.

## Decisión

- Function calling con dos herramientas: `submit_topology` (esquema de Topology con enum de roles del
  catálogo y parámetros tipados por rol) y `report_unsupported` (motivo + roles más cercanos).
- El prompt de sistema contiene un **resumen compacto del catálogo** como **prefijo estable** (orden
  determinista) para maximizar los aciertos de caché del proveedor; lo variable (prompt del usuario y feedback
  de corrección) va al final.
- Una Topology con un rol inexistente o parámetros fuera de rango falla en la **validación seca** y vuelve al
  LLM como feedback (ADR-0018), sin bootear.
- `report_unsupported` termina el flujo con un mensaje claro y sugerencias; no cuenta como fallo de build y se
  registra en las métricas de evaluación.
- El brazo de línea base de `eval` sigue siendo «el mismo LLM genera un script» y se verifica con el mismo
  contrato (ADR-0019).

## Consecuencias

- Costo por llamada medible y optimizable; el catálogo se puede podar por relevancia si crece mucho.
- Mejor honestidad: el sistema distingue «no puedo» de «lo hice mal».

## Alternativas descartadas

- **Enviar el catálogo completo en cada reintento sin orden estable**: pierde el caché y encarece.
- **Dejar que el LLM invente roles**: contradice ADR-0025.
