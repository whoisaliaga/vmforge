# ADR-0037 — Alcance de la entrega: sistema y diseño experimental; la ejecución de la evaluación es la siguiente etapa

**Estado:** aceptada · 2026-12-20 · decidida por el autor al cerrar el repositorio para su presentación

## Contexto

El ADR-0034 y el ADR-0035 definen una evaluación experimental completa (3 brazos, 40 prompts, 3 repeticiones,
hipótesis H1–H6, preregistro). Ejecutarla exige construir el arnés de tres brazos, correr un piloto y una corrida
completa con la API real, y analizar los resultados. El repositorio debe presentarse sin documentos con
marcas de borrador ni listas de tareas abiertas.

## Decisión

1. **Esta entrega incluye** el sistema (v1 y v2, verificado con VMs reales, con una llamada real de `spec` y un
   `build` completo con LLM validados) y el **diseño experimental completo** como protocolo.
2. **La ejecución de la evaluación** (construcción del arnés de tres brazos, piloto, corrida completa y análisis) es
   **la siguiente etapa** del proyecto y queda fuera de esta entrega.
3. **No se afirma ningún resultado** de la evaluación: ninguna hipótesis se declara confirmada ni refutada, y las
   tablas de resultados no existen.
4. Los documentos no contienen marcas de borrador. Lo que no se midió se declara como «no registrado» o como
   límite en el informe.

## Consecuencias

- El repositorio es presentable: lo que dice es verificable y lo que no se hizo está declarado como alcance.
- Se mantiene la integridad científica: el protocolo está fijado antes de ejecutar (evita afinarlo a posteriori).
- El criterio de cierre de `docs/alcance.md` §7 describe el cierre de la **etapa de evaluación**, no de esta entrega.

## Alternativas descartadas

- **Ejecutar la evaluación antes de presentar:** exige construir el arnés y varias horas de corrida; se pospone.
- **Presentar el diseño como si fueran resultados:** contradice el principio de no afirmar lo que no se midió.
