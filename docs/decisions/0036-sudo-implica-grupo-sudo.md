# ADR-0036 — `sudo: true` concede la capacidad y la pertenencia al grupo `sudo`

**Estado:** aceptada · 2026-12-20 · evidencia: primera construcción real con LLM (`vmforge build "…usuario deploy…"`)

## Contexto

La primera ejecución de `build` con el LLM real terminó en `verified: false`. El modelo había generado una spec
válida con `users: [{name: deploy, sudo: true}]` y el sistema agotó sus reintentos (`retries: 2`) con el mismo
fallo en la VM viva y en la imagen as-built:

```
failed: user.deploy.sudo
  expected: member of sudo group
  observed: not a member of sudo group
```

Causa medida en el código, no en el modelo: el renderer traducía `sudo: true` solo a la regla de sudoers de
cloud-init (`sudo: "ALL=(ALL) NOPASSWD:ALL"`), que da la capacidad pero **no** agrega al usuario al grupo `sudo`;
el verificador, por su parte, observa `id -nG` y exige esa pertenencia (ADR-0012: sin privilegios). Resultado:
**ninguna spec con `sudo: true` podía verificarse**. Afectaba a 10 de las 30 specs de referencia de la suite de
evaluación y pasó inadvertido porque los smokes y ejemplos usaban `sudo: false`.

## Decisión

1. Con `sudo: true`, el renderer emite **ambas cosas**: la regla de sudoers `NOPASSWD` (la que realmente permite
   usar `sudo`, porque el usuario no tiene contraseña) **y** `groups: [sudo]` (lo que observa el verificador y lo
   que un operador entiende por «puede usar sudo»).
2. Con `sudo: false` la salida **no cambia**: el campo `groups` se omite.
3. El contrato de verificación no cambia: «miembro del grupo `sudo`» sigue siendo el check.

## Consecuencias

- La spec que fallaba pasa: `verified: true`, 16 checks vivos y 16 as-built, en VM real. El mismo prompt, repetido
  con el LLM real después del arreglo, terminó con `verified: true` (16 + 16) y costó USD 0,000227.
- Regresión: la suite (14 paquetes) y los smokes reales `TestSmokeRealVM` (53 s) y `TestSmokePackagesDurable`
  (73 s) pasan.
- Sirve de ejemplo de lo que la evaluación con API real puede descubrir: un defecto latente del sistema, no del
  modelo. Ningún brazo de la evaluación habría podido tener éxito en esos 10 prompts antes de este arreglo.
- Ortogonal: que el modelo agregue `sudo: true` sin que se pida es un comportamiento del LLM, no un defecto de
  este ADR; es material para la hipótesis H6.

## Alternativas descartadas

- **Cambiar el verificador para aceptar la regla de sudoers:** exigiría leer `/etc/sudoers.d` (privilegiado) o
  ejecutar `sudo -l`, contra ADR-0012.
- **Solo `groups: [sudo]` sin la regla `NOPASSWD`:** el usuario no tiene contraseña, así que no podría usar sudo.
