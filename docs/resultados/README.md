# Resultados de la evaluación

**Este directorio está reservado para la evaluación experimental**, que no se ejecutó en esta entrega: no hay datos
ni resultados. Se llenará en las fases F2 (piloto) y F3 (corrida completa) de [alcance.md](../alcance.md#7-estrategia-fases-y-criterio-de-cierre).

## Qué va a contener

| Archivo | Contenido |
|---|---|
| `piloto/` | Resultados de la fase F2 (1 repetición, 6 prompts, 3 brazos): costos y tiempos medidos |
| `corrida-principal/` | JSON crudo por brazo y repetición de la fase F3 con el modelo principal |
| `corrida-secundaria/` | Grupo B con el segundo modelo (complementario) |
| `tablas.md` | Tablas del informe, **generadas** a partir de los JSON (nunca escritas a mano) |
| `ENTORNO.md` | Modelo, precios, fecha, equipo y hash del commit de cada corrida |

## Reglas

1. **Lo preregistrado no se toca.** Los prompts, referencias, prompts de los brazos, métricas e hipótesis quedan
   congelados en la etiqueta de git `eval-prereg` antes de la corrida completa.
2. **Datos crudos primero.** Las tablas del informe se derivan de los JSON archivados aquí; si no hay JSON, no hay cifra.
3. **Los fallos se informan.** Una corrida interrumpida o un prompt que no pudo correrse se documenta con su causa;
   no se descarta en silencio.
4. **Si hubo que corregir algo tras ver resultados,** se crea un ADR nuevo y se conservan **ambas** corridas.
5. **Sin secretos.** Los resultados no deben incluir claves ni tokens; se revisan antes de publicar.

Hipótesis y plan de análisis: [hipotesis.md](../hipotesis.md).
