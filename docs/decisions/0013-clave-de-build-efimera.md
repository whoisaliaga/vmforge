# ADR-0013 — Clave de build efímera

**Estado:** aceptada · 2026-12-19

## Contexto

La VMSpec declara `users[].ssh_keys` como claves **públicas** (S4 muestra `["<clave pública>"]`). El LLM no
puede inventar una clave privada, y el arnés necesita entrar por SSH para verificar. Sin una llave privada
conocida por vmforge no hay forma de conectarse a la VM.

## Decisión

- vmforge genera un **par ed25519 efímero por build**.
- La clave pública se inyecta en `authorized_keys` de **cada usuario declarado** en la spec (además de las
  `ssh_keys` que declare la spec).
- La privada **no entra en la imagen**: se guarda en un temporal del host durante el build y se borra al
  terminar; el manifest registra su fingerprint SHA-256.
- Las `ssh_keys` de la spec son opcionales; si están, el esquema exige líneas de clave pública válidas
  (nada de placeholders tipo `<clave pública>`).

## Consecuencias

- La verificación por SSH funciona sin pedirle una llave privada al usuario.
- La imagen entregada queda con la pública de build autorizada (documentado; el usuario rota claves).
- La clave de build queda auditada en el manifest por su fingerprint, no por la privada.

## Alternativas descartadas

- **Pedirle la llave privada al usuario**: inviable y un mal manejo de secretos.
- **Usuario `verifier` con sudo**: ver ADR-0012 (agrega privilegiado no pedido).
- **Habilitar login root**: contradice S5.
