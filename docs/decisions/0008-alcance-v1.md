# ADR-0008 — Alcance v1: v2/v3 fuera

**Estado:** aceptada · 2026-12-19

## Contexto

La hoja de ruta incluye:

- **v2**: laboratorios de red (multi-NIC, rutas, topologías multi-VM con libvirt).
- **v3**: entornos de seguridad aislados con debilidades didácticas de catálogo cerrado.

El propio análisis de riesgos del usuario llama "alcance excesivo" a este riesgo. El objetivo de portafolio es
un producto real y demostrable, no un roadmap de intenciones. v3 además es un imán de críticas para un repo público.

## Decisión

v1 = **servidores base Linux** y **stacks de aplicación** (paquetes, usuarios, SSH, firewall; Docker host, Nginx,
base de datos). v2 y v3 quedan fuera de v1.

`internal/runner` e `internal/manifest` se diseñan con interfaces extensibles (para que puedan crecer),
pero **no se planifica** libvirt ni redes multi-VM ahora.

## Consecuencias

- Foco: se entrega algo que funciona en lugar de algo a medias en tres frentes.
- `runner` queda con el contrato mínimo: arrancar, esperar, ejecutar comandos, detener. Suficiente para crecer después.
- La sección de cobertura del README puede mostrar v2/v3 como trabajo futuro sin prometerlos.

## Alternativas descartadas

- **Incluir v2/v3 en el plan de v1**: diluye el esfuerzo y retrasa el entregable que demuestra la tesis.
