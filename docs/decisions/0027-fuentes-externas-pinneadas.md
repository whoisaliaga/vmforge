# ADR-0027 — Fuentes externas pinneadas (`sources`) y despliegue de repositorios

**Estado:** aceptada (solo modo A) · 2026-12-19 · confirmada por el usuario: «Solo copiar e instalar con rol curado»

**Resolución:** el **modo B queda descartado en v2** (no se implementa `--allow-repo-code` ni `untrusted_code`).
Se puede reabrir con un ADR nuevo si el usuario lo pide.

## Contexto

El usuario pregunta si se puede «desplegar cierto repositorio». Traer contenido externo es el mayor riesgo de
cadena de suministro. Hay dos cosas muy distintas: **traer** el código y **ejecutarlo**.

## Decisión

- Toda fuente externa es un `source` tipado y **pinneado**: `git` (URL + commit SHA completo, nunca rama o tag),
  `archive` (URL + sha256), `apt_repo` (URL + huella de la clave). Hosts contra una **allowlist configurable**.
  Sin pin no hay build.
  **El control de integridad real es el pin (sha256 o commit), no el host**: el spike V2 mostró que las
  descargas siguen redirecciones a otros hosts (la allowlist solo valida la URL inicial), así que la allowlist
  es defensa en profundidad y la verificación del hash ocurre antes de extraer (ADR-0026).
- **Modo A (por defecto, seguro):** el repo se copia a una ruta y lo instala un **rol curado** (por ejemplo un
  rol `static-site` o `systemd-service` con parámetros tipados). El código del repo no corre durante el build.
- **Modo B (opt-in, riesgoso):** el repo define comandos de build/arranque. Solo con `--allow-repo-code`
  (consentimiento explícito); el manifest registra `untrusted_code: true`, el SHA y el origen. La VM es la
  frontera de aislamiento: sin montajes del host, red `user` y sin credenciales del host en la imagen.

## Consecuencias

- Reproducibilidad y auditoría: el manifest nombra exactamente qué commit/archivo se desplegó.
- El modo B ejecuta código no confiable dentro de una VM desechable; el arnés de verificación debe tratar a esa
  VM como hostil (timeouts duros, no confiar en su salida más allá de los checks).
- Si el usuario no quiere el modo B, queda fuera del producto sin afectar al resto.

## Alternativas descartadas

- **Ramas o tags**: mutables, rompen la auditoría.
- **Ejecutar siempre el repo**: contradice S5 sin consentimiento.
