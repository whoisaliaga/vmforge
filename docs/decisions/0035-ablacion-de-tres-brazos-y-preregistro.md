# ADR-0035 — Ablación de tres brazos, hipótesis ordenadas y preregistro

**Estado:** aceptada · 2026-12-20 · enmienda a [ADR-0034](0034-alcance-y-estrategia-de-evaluacion.md) (puntos 1, 3, 4 y 5);
decidida por el agente por delegación expresa del autor, que pidió fortalecer el diseño de investigación.

## Contexto

El ADR-0034 comparaba vmforge contra un brazo base débil (un script, sin reintentos). Esa comparación está
**confundida**: vmforge combina tres mecanismos (catálogo, verificación en VMs reales y reintentos con feedback) y
si gana no se sabe cuál lo explica, mientras que la pregunta de investigación habla del **catálogo**. Además, una
línea base débil se puede descartar como hombre de paja, la suite la escribe el propio autor y no había plan
anti-sesgo ni interpretación fijada de antemano.

## Decisión

1. **Tres brazos** (ablación): **B0** base (un script, sin reintentos), **B1** base + bucle (scripts libres con el
   mismo feedback y el mismo máximo de 3 intentos que vmforge) y **B2** vmforge. B2 contra B1 aísla el catálogo;
   B1 contra B0 aísla la verificación y los reintentos.
2. **Hipótesis H1–H6 ordenadas**; la principal (H1) compara B2 contra **B1** en topologías, no contra B0. Se
   agregan H3 (aporte del bucle) y H6 (violaciones de política).
3. **Interpretación fijada antes de ver datos** (tabla de resultados posibles en `docs/alcance.md` §1.3): ningún
   resultado, incluido «el catálogo no aporta éxito», obliga a cambiar el alcance.
4. **Igualdad de condiciones** documentada (`alcance.md` §4.2): mismo modelo, prompt, contrato, información,
   presupuesto de intentos y feedback; B0/B1 no reciben el catálogo; su asimetría de privilegios se declara.
5. **Preregistro:** etiqueta de git `eval-prereg` que congela prompts, referencias, prompts de los brazos,
   métricas e hipótesis antes de la corrida completa; revisión del asesor de 10 prompts al azar.
6. **Modelo secundario** (complementario): solo el grupo B, para acotar si la ordenación de brazos depende del
   modelo. No es requisito de cierre.
7. **Presupuesto:** topes de 12 USD (principal) y 3 USD (secundario); piloto obligatorio (F2).

## Consecuencias

- La conclusión principal responde la pregunta real y resiste la objeción de la línea base débil.
- Cuesta ≈ 50 % más de corridas (≈ 8–10 h de VMs y pocos USD); el mecanismo ya existe (el bucle de corrección),
  falta un brazo que lo use con scripts libres.
- El estudio queda mejor protegido contra el sesgo del autor, a costa de disciplina: lo preregistrado no se toca.
- Sigue sin generalizar (un dominio, un equipo, 6 roles); se declara como amenaza.

## Alternativas descartadas

- **Mantener dos brazos:** la ganancia de B2 sobre B0 mezclaría catálogo y verificación.
- **Añadir un experto humano como brazo:** costoso y fuera de alcance; queda como trabajo futuro.
- **Comparar muchos modelos:** otra pregunta de investigación; se usa solo uno secundario y acotado.
- **Más roles o escenarios para ganar «fuerza»:** aumenta esfuerzo sin mejorar la validez interna.
