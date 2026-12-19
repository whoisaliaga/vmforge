# ADR-0025 — Catálogo de roles como datos versionados; el LLM elige y parametriza

**Estado:** aceptada · 2026-12-19 · confirmada por el usuario: «Catálogo fijo y revisado»

**Alcance de la aceptación:** tiers T0 y T1 (catálogo del proyecto, revisado, con smoke por rol). El tier T2
(recetas locales del usuario) **no** fue elegido y queda fuera de v2; se podría reabrir con un ADR nuevo.

## Contexto

El usuario pide no limitar el sistema a ONOS y OpenStack: «un universo un poco más amplio». Diseñar producto por
producto obliga a escribir Go por cada producto y mantiene el universo cerrado. En v1 la frontera de
seguridad es que el LLM no ejecuta nada (S3.1).

## Decisión

- Un **rol** es una receta en YAML versionada en el repo (`catalog/roles/*.yaml`): parámetros tipados, paquetes,
  fuentes pinneadas, acciones tipadas (ADR-0026), servicios, puertos, `provides/requires` y checks (ADR-0030).
- El LLM **elige roles y rellena parámetros** (ADR-0031); no escribe recetas ni comandos.
- Tres niveles de confianza: T0 núcleo (Go), T1 curado (en el repo, revisado, con smoke), T2 local (directorio
  del usuario, marcado `untrusted` en el manifest). El LLM no autora roles en tiempo de ejecución; el universo
  crece por autoría asistida fuera de línea con revisión humana.

## Consecuencias

- Agregar un producto = agregar un YAML + su smoke, sin tocar el motor.
- Se mantiene la frontera «el LLM no ejecuta nada».
- Costo: el catálogo hay que curarlo y pinnearlo; un rol sin smoke no entra al catálogo T1.

## Alternativas descartadas

- **El LLM compone recetas libremente**: reintroduce ejecución de contenido generado (contradice S3.1/S5).
- **Un paquete Go por producto**: no escala y mezcla mecanismo con contenido.
