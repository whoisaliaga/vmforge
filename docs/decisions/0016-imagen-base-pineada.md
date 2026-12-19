# ADR-0016 — Imagen base pineada a URL fechada + caché con SHA-256

**Estado:** aceptada · 2026-12-19

## Contexto

La URL `https://cloud-images.ubuntu.com/noble/current/...` rota: el día que upstream publica una imagen
nueva, un checksum pineado deja de coincidir. La imagen medida en el spike T1 (2026-12-19) es:

- `ubuntu-24.04` → `https://cloud-images.ubuntu.com/noble/20261215/noble-server-cloudimg-amd64.img`
  (verificado: HTTP 200 y mismo `Content-Length` 607831552 que `current`)
- SHA-256 `8b30889c4dd7210ebb9a875fb57ea0a678064afcbeea2c73fc921352dacf8757`
- `qemu-img info`: qcow2, virtual size 3.5 GiB

## Decisión

- El catálogo de bases (`internal/build`) apunta a la URL **fechada** `.../20261215/...` con su SHA-256.
- Caché local en `os.UserCacheDir()/vmforge` (configurable para tests y runs). Descarga a un temporal y
  renombrado atómico; si el archivo cacheado existe se re-verifica el SHA-256 antes de usarlo.
- Un mismatch de SHA-256 es error explícito (no se repite la descarga silenciosamente).

## Consecuencias

- Builds repetibles contra la misma imagen base; sin re-descargar 607 MB.
- Si upstream cambia el archivo de esa fecha, falla con error claro en vez de construir sobre otra cosa.
- Actualizar la base es un cambio deliberado del catálogo (nueva entrada + nuevo ADR si cambia el contrato).

## Alternativas descartadas

- **URL `current`**: rota y rompe el checksum sin aviso.
- **Descargar siempre**: lento y depende de red en cada build.
