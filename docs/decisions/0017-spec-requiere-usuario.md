# ADR-0017 — La VMSpec debe declarar al menos un usuario

**Estado:** aceptada · 2026-12-19

## Contexto

El arnés de verificación entra por SSH **como un usuario declarado** (ADR-0012/0013). Una spec sin `users`
no ofrece ninguna credencial de entrada y la verificación descrita en S6 no puede ejecutarse; `WaitReady`
tampoco tiene como conectarse.

## Decisión

`spec.Validate` exige `users` no vacío (al menos un usuario declarado). El primer usuario declarado se usa
para el `WaitReady` y la sesión de verificación; la clave de build se inyecta en todos los declarados.

## Consecuencias

- Toda spec verificable tiene al menos un usuario con `authorized_keys` (la clave de build siempre se inyecta).
- Una spec sin usuarios falla en validación con un mensaje claro, no a mitad de build.

## Alternativas descartadas

- **Usuario de verificación oculto**: descartado en ADR-0012/0013 (privilegiado no pedido / usuario no pedido).
- **Permitir specs sin usuarios y saltar verificación**: rompe S6 y la definición de "verificada".
