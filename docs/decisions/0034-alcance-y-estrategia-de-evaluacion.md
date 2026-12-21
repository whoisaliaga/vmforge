# ADR-0034 — Alcance cerrado y estrategia de evaluación v2

**Estado:** aceptada, **enmendada por [ADR-0035](0035-ablacion-de-tres-brazos-y-preregistro.md)** (los brazos pasan de dos a tres y las hipótesis se reordenan) · 2026-12-20 · decidida por el agente por delegación expresa del autor; pregunta aprobada por el autor.

## Contexto

El producto (v1 + v2 con 6 roles) estaba construido y verificado, pero el proyecto de investigación carecía de
una pregunta contrastable, de métricas cerradas y de un criterio de cierre. Dos puntos seguían abiertos: la línea
base para topologías (`verification.md` §8.7) y el tamaño del universo (catálogo). Sin cerrarlos, el alcance
puede crecer (más roles, más modelos) o encogerse (evaluar solo lo fácil) sin que nadie lo decida.

## Decisión

1. **Pregunta (aprobada por el autor):** ¿puede un LLM, restringido a elegir y parametrizar roles de un catálogo
   curado, generar infraestructura verificable con una tasa de éxito y un costo mejores que generar scripts libres
   bajo el mismo arnés de verificación? Con cuatro hipótesis refutables (H1–H4, `docs/alcance.md` §1).
2. **Catálogo congelado en 6 roles.** ONOS y OpenStack quedan fuera y declarados como trabajo futuro.
3. **Suite de 40 prompts:** los 30 de una VM (ya existentes), 7 de topología y 3 fuera de catálogo (ADR-0019
   admite 30–50).
4. **Línea base multi-VM = la propuesta de §8.7:** el arnés levanta VMs *stock* con los nombres, IP y redes de la
   topología de referencia y se las entrega al brazo base como dato; el LLM devuelve **un script por nodo**.
   Ambos brazos se verifican con los mismos checks derivados de la referencia.
5. **Rigor:** 3 repeticiones por prompt y brazo; proporciones con intervalo de Wilson 95 %, sin declarar
   significancia; **un solo modelo**; métrica primaria = éxito total; el resto de métricas, cerradas de antemano.
6. **Tope de gasto de 10 USD** que corta la corrida, y **piloto obligatorio** (F2) antes de la corrida completa para
   reemplazar las estimaciones por mediciones.
7. **Control de cambios:** lo que no esté en `docs/alcance.md` queda fuera; cambiarlo requiere un ADR nuevo y la
   aprobación del autor.

## Consecuencias

- El resultado es defendible: mismo LLM, mismo contrato, intervalos declarados y hipótesis refutables.
- Se pierde generalidad a propósito (un modelo, un equipo, 6 roles); se declara como amenaza a la validez.
- El grupo C permite medir también el rechazo correcto, no solo el éxito.
- El prompt del brazo base se congela **antes** de ver resultados para no afinarlo a posteriori.
- V11 deja de ser una cuestión abierta y pasa a ser la fase F1 de una estrategia con cierre.

## Alternativas descartadas

- **Ampliar el catálogo (más roles, ONOS):** aumenta el esfuerzo sin responder la pregunta.
- **Comparar varios modelos:** otra pregunta de investigación; multiplica costo y tiempo.
- **Línea base «un solo script para toda la topología»:** el arnés no sabría a qué VM aplicar cada parte.
- **Una sola repetición por prompt:** una proporción sin dispersión no resiste la no determinación del LLM.
- **Declarar significancia estadística:** con ~40 prompts y 3 repeticiones sería sobreinterpretar.
