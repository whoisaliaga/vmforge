# ADR-0023 — Proveedor LLM: API OpenAI-compatible (`llmapi`), modelo `deepseek-v4.1-flash-1214-economy`

**Estado:** aceptada · 2026-12-19

## Contexto

El usuario fija el proveedor y el modelo:

```
POST https://api.llmapi.ai/v1/chat/completions
Authorization: Bearer $LLM_API_KEY
model: deepseek-v4.1-flash-1214-economy
```

La API es compatible con OpenAI `/chat/completions`; reemplaza al SDK de Anthropic usado hasta ahora.

## Decisión

- `internal/llm` habla chat completions OpenAI-compatible con `net/http` (sin SDK): base URL
  `https://api.llmapi.ai/v1` (override `LLM_BASE_URL`), clave `LLM_API_KEY`, modelo default
  `deepseek-v4.1-flash-1214-economy` (`--model` / `VMFORGE_MODEL` lo overridean).
- Generación de spec: **function calling** con herramienta `submit_vm_spec` (el mismo JSON Schema de VMSpec);
  si el modelo no devuelve `tool_calls`, fallback: parsear `message.content` (quitando fences) como JSON de
  VMSpec y decodificar estricto igual que antes (campos desconocidos → error).
- Script del brazo base: chat completion en texto plano (mismo manejo de fences).
- `usage` de la respuesta → `TokenUsage{TokensIn, TokensOut, CacheTokens}` (incluye tokens cacheados si vienen).
- Se elimina la dependencia `github.com/anthropics/anthropic-sdk-go`.
- Las interfaces `SpecGenerator`/`ScriptGenerator`/`UsageReporter` no cambian (ADR-0009 sigue vigente).

## Consecuencias

- Proveedor y modelo intercambiables por configuración; los tests usan `httptest` (sin red).
- Riesgo: soporte de function calling del modelo/proveedor; el fallback de `content` cubre el caso básico.
- `ANTHROPIC_API_KEY` deja de usarse; se usa `LLM_API_KEY`.

## Alternativas descartadas

- **Mantener el SDK de Anthropic**: no corresponde al proveedor pedido.
- **Depender de un SDK de OpenAI**: innecesario; un cliente HTTP pequeño y testeado alcanza.
