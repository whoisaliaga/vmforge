# ADR-0024 — Precios y costo visibles (tokens y USD)

**Estado:** aceptada · 2026-12-19

## Contexto

El usuario pide ver precio en dólares y tokens desde la interfaz. Precios del modelo
`deepseek-v4.1-flash-1214-economy`, por 1M de tokens (USD): input **0.12**, output **0.48**, cache **0.002**.

## Decisión

- Tabla de precios por modelo (`input`, `output`, `cache`, USD por 1M tokens) y `CostUSD(TokenUsage, model)`.
- `TokenUsage` separa `TokensIn`, `TokensOut` y `CacheTokens`.
- La CLI muestra tokens y USD: `spec` (resumen de la llamada), `build` (resumen), `eval` (tabla por brazo y total).
- El manifest registra `usage` y `cost_usd`.
- Modelo sin precio conocido → se muestran sólo tokens (no se inventa costo).

## Consecuencias

- Consumo transparente y auditable; el costo es una estimación con la tabla vigente (actualizable si cambian
  los precios).
- Los tokens cacheados se cobran a la tarifa `cache`.

## Alternativas descartadas

- **No mostrar costo**: pedido explícito del usuario.
- **Un total único sin separar cache**: pierde la tarifa diferenciada.
