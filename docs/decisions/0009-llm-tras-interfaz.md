# ADR-0009 — LLM tras la interfaz `SpecGenerator`

**Estado:** aceptada · 2026-12-19

## Contexto

El SDK de Anthropic para Go es menos maduro que los de Python/TypeScript, y el LLM es la parte más
reemplazable del sistema (el aporte está en la spec tipada y en la verificación). La arquitectura no debería
depender del SDK, del modelo elegido ni de la red.

## Decisión

`internal/llm` expone una interfaz angosta:

```
SpecGenerator: (prompt string, feedback []CheckFailure) → (VMSpec, error)
```

con dos implementaciones: cliente Claude con tool use (producción) y un mock determinista para tests.
El resto del sistema conoce sólo la interfaz.

## Consecuencias

- El bucle de corrección y el flujo completo se testean sin red y sin costo de API.
- Cambiar de modelo o de SDK no toca el resto del código.
- El prompt y el esquema de tool use quedan encapsulados en un paquete; su evolución es independiente.

## Alternativas descartadas

- **Llamar al SDK directo desde el flujo de build**: acopla tests a la red y mezcla responsabilidades.
- **Elegir otro lenguaje solo por el SDK**: Go es el lenguaje correcto para el control de VMs y el resto del sistema;
  aislar el LLM resuelve el punto débil del SDK.
