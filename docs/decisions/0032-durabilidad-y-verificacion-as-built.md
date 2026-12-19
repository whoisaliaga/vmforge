# ADR-0032 — Imágenes entregadas: durabilidad (`sync`) y verificación «tal como salió»

**Estado:** aceptada (puntos 1 y 2) · 2026-12-19 · el punto 3 queda **pendiente de decisión del usuario**
**Evidencia:** medición con VM real (3 de 3) y test RED→GREEN con VM real.

## Contexto

Hallazgo medido sobre la v1: construir una spec con `packages: [nginx]` y firewall `22/80` terminaba con
`verified: true` y 16 de 16 checks. Pero al arrancar **la imagen entregada** con un seed de solo acceso (sin
reinstalar nada) fallaban `pkg.nginx` («not installed»), `svc.nginx.service` («inactive»), `fw.default_deny`
(el puerto temporal era alcanzable) y `port.tcp/80.listen`. Es decir, la imagen que recibía el usuario **no
contenía** lo que el build había verificado. Ocurrió 3 de 3 veces. La v1 lo ocultaba porque su `verify`
re-renderizaba el seed con los paquetes y el firewall y los volvía a instalar y aplicar.

Qué se midió y qué no: el `sync` dentro del guest antes de detener QEMU corrige el defecto (el mismo test pasa
tras agregarlo). La causa interna exacta (caché de páginas del guest, metadatos de qcow2 en QEMU o ambas) **no
se aisló**. Una spec sin paquetes (solo firewall) no reproducía el fallo, por eso el smoke mínimo no lo veía.
En topologías el mismo defecto apareció como archivos de 0 bytes extraídos por las acciones de un rol (V8c).

## Decisión

1. **`sync` en el guest antes de detener la VM** y aplanar la imagen, tanto en `RunBuild` (v1) como en
   `RunTopology`. Si el `sync` falla, el build falla.
2. **`verify` observa la imagen tal como se entregó** (v1 y topologías): arranca un overlay nuevo con un seed de
   solo acceso (`AccessOnly`: usuarios, clave nueva, red e intérprete; sin paquetes, sin archivos de rol, sin
   acciones, sin re-aplicar el firewall). Lo que no está persistido en la imagen se ve como fallo.
3. **(Pendiente de decisión)** Hoy un build solo verifica la VM *viva*; la imagen final se comprueba únicamente
   si el usuario ejecuta `verify`. La garantía fuerte sería que `build` termine con un arranque «as-built» de
   la imagen aplanada y que `verified` exija ambos resultados. Costo estimado: ~25 s más por VM (un segundo
   arranque). Alternativa: dejarlo como paso explícito (`verify`) y avisarlo en la salida de `build`.

## Consecuencias

- Una regresión de persistencia ya no pasa inadvertida: el test `TestSmokePackagesDurable`
  (`VMFORGE_SMOKE_PACKAGES=1`, `nginx` + firewall) falla sin el `sync` y pasa con él.
- `verify` de v1 cambia de semántica: antes reinstalaba/re-aplicaba; ahora observa. Es una corrección de la
  promesa de ADR-0006, no un cambio de contrato visible para quien lo usa bien.
- La afirmación «imagen verificada» seguirá siendo más débil que «VM verificada» hasta que se decida el punto 3.

## Alternativas descartadas

- **Apagar el guest con `poweroff` en vez de `sync` + SIGTERM**: más lento y más estado que controlar; `sync`
  basta según la medición. Se puede reconsiderar si aparece otra pérdida.
- **Dejar `verify` re-aplicando paquetes y firewall**: es lo que ocultó el defecto.
