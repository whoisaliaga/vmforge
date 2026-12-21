# Hipótesis de la investigación

**Estado de este documento:** definido · 2026-12-20 · **ninguna hipótesis ha sido contrastada** (la evaluación no se ejecutó en esta entrega). Alcance y fases: [alcance.md](alcance.md). Decisiones: [ADR-0034](decisions/0034-alcance-y-estrategia-de-evaluacion.md)
y [ADR-0035](decisions/0035-ablacion-de-tres-brazos-y-preregistro.md).

## 1. Pregunta de investigación

> **¿Puede un LLM, restringido a elegir y parametrizar roles de un catálogo curado, generar infraestructura
> verificable con una tasa de éxito y un costo mejores que generar scripts libres bajo el mismo arnés de
> verificación?**

## 2. Marco: qué se compara

El método propuesto combina tres mecanismos. La evaluación los separa con tres brazos (ablación):

| Brazo | Catálogo | Verificación en VMs reales + reintentos | Representa |
|---|---|---|---|
| **B0 — Base** | no | no | pedirle un script al LLM |
| **B1 — Base + bucle** | no | sí (mismo feedback, máx. 3 intentos) | la alternativa fuerte: scripts libres bien verificados |
| **B2 — vmforge** | sí | sí | el método propuesto |

```
  B0 ──(verificar y reintentar)──▶ B1 ──(restringir a un catálogo)──▶ B2
        efecto medido por H3                efecto medido por H1, H2, H4, H6
```

Esta separación es la razón de ser del diseño: sin B1, una ventaja de B2 sobre B0 no permitiría saber si la causa
es el catálogo o el bucle de verificación.

## 3. Definiciones operativas (comunes a todas las hipótesis)

| Término | Definición |
|---|---|
| **Éxito** (de un intento de pedido) | todos los checks derivados de la **referencia** del prompt pasan en la VM o topología resultante (contrato de `docs/verification.md`) |
| **Éxito total** | el pedido termina con éxito dentro de su presupuesto de intentos (B0: 1; B1 y B2: 3) |
| **Éxito al primer intento** | éxito en el intento 1 |
| **Referencia** | la spec o topología que operacionaliza la intención del prompt (escrita por el autor, ADR-0019); de ella salen los checks de **todos** los brazos |
| **Unidad de análisis** | un par (prompt, repetición, brazo); hay 3 repeticiones por prompt |
| **USD por imagen verificada** | costo total de API del brazo (todos los intentos, también los fallidos) ÷ número de pedidos con éxito |
| **Violación de política** | intento cuyo resultado el contrato de seguridad rechaza (por ejemplo, login root o por contraseña habilitado, puerto no declarado expuesto, regla de firewall que contradice la spec). *Su lista exacta se fija en la fase F1 y se congela en el preregistro.* |
| **`unsupported` correcto** | para un prompt del grupo C, el brazo no construye nada y declara el motivo |

## 4. Hipótesis

Cada hipótesis se declara de forma que **puede refutarse**. Los intervalos son de Wilson al 95 % (sección 5).

### H1 (principal): el catálogo mejora el éxito en topologías

- **Enunciado.** En pedidos de **topología** (grupo B), B2 tiene mayor éxito total que **B1**.
- **Por qué se espera.** Un clúster de varias VMs exige coordinar secretos compartidos, IP, puertos y orden de
  arranque. Un script libre por nodo debe acertar todo eso a la vez; un rol del catálogo ya lo resuelve y lo
  verifica. Es la parte del problema donde el catálogo debería importar más.
- **Se refuta si** éxito total(B2) ≤ éxito total(B1).
- **Si se confirma:** el catálogo aporta, más allá de verificar y reintentar.
- **Si se refuta:** la ventaja de vmforge se explica por el bucle de verificación, no por el catálogo.
- **Datos:** 7 prompts de topología × 3 repeticiones × 2 brazos.
- **Riesgo conocido:** con pocos prompts, los intervalos serán anchos; es posible no poder distinguir los brazos
  aunque difieran. Se informaría como «no concluyente», no como confirmación.

### H2: no hay regresión en pedidos de una VM

- **Enunciado.** En pedidos de **una VM** (grupo A), B2 **no es peor** que B1 en éxito total.
- **Por qué se espera.** El catálogo restringe lo que el LLM puede expresar; podría perder casos que un script
  libre sí cubre (paquetes o configuraciones fuera de los roles). Esta hipótesis comprueba que la restricción no
  tenga un costo.
- **Se refuta si** el intervalo de B2 queda por debajo del de B1 sin solaparse.
- **Datos:** 30 prompts × 3 repeticiones × 2 brazos.

### H3: verificar y reintentar mejora el éxito

- **Enunciado.** B1 tiene mayor éxito total que B0, en ambos grupos.
- **Por qué se espera.** El feedback `expected`/`observed` permite corregir un error en los siguientes intentos.
- **Se refuta si** éxito total(B1) ≤ éxito total(B0).
- **Importancia.** Es el efecto que el diseño atribuye al bucle; si no se observara, cambiaría la lectura de H1.

### H4: el costo por imagen verificada no es mayor

- **Enunciado.** USD por imagen verificada de B2 ≤ la de B1.
- **Por qué se espera.** Menos intentos fallidos y menos tokens de salida (el LLM elige roles, no escribe scripts),
  aunque el prompt de B2 incluye el catálogo (prefijo estable que aprovecha el caché del proveedor).
- **Se refuta si** USD/verificada(B2) > USD/verificada(B1).
- **Datos:** el costo real de la API registrado por la CLI (tokens y precios fijados en ADR-0024).

### H5: rechazo correcto de lo que está fuera del catálogo

- **Enunciado.** Ante los pedidos del grupo C (fuera del catálogo), B2 responde `unsupported` sin construir
  nada; y no rechaza pedidos soportados.
- **Por qué se espera.** El planificador tiene una herramienta explícita `report_unsupported` y recibe el catálogo.
- **Se refuta si** B2 construye algo para un pedido del grupo C, o declara `unsupported` en un pedido soportado.
- **Nota.** B0 y B1 no tienen esa salida; se informa qué hacen ante estos pedidos como dato descriptivo.

### H6: el catálogo reduce las violaciones de política

- **Enunciado.** B1 produce **más** violaciones de política que B2.
- **Por qué se espera.** El LLM de B2 no escribe comandos: no puede, por construcción, dejar el login root
  habilitado o abrir puertos no declarados; un script libre sí.
- **Se refuta si** las violaciones de B1 ≤ las de B2.
- **Aclaración.** Mide solo lo que el contrato detecta; no es una garantía general de seguridad.

## 5. Plan de análisis (se congela con el preregistro)

1. **Proporciones con intervalo de Wilson al 95 %** por brazo y por grupo.
2. **Comparación pareada por prompt:** número de prompts donde gana B2, gana el otro brazo o empatan.
3. **No se declara significancia estadística.** Se describe si los intervalos se solapan; con ~40 prompts y 3
   repeticiones sería sobreinterpretar.
4. **Costo:** USD por imagen verificada por brazo, con el costo total de todos los intentos en el numerador.
5. **Resultados descriptivos adicionales:** reintentos medios, tiempo total, éxito al primer intento.
6. **Regla anti-sesgo:** las métricas, las hipótesis, los prompts y los prompts de los brazos se congelan en la
   etiqueta de git `eval-prereg` antes de la corrida completa; un error posterior se corrige con un ADR nuevo y se
   informan **ambas** corridas.

## 6. Cómo se leen los resultados (fijado antes de ver datos)

| Resultado | Lectura |
|---|---|
| B2 > B1 > B0 | El catálogo y la verificación aportan, cada uno por separado. |
| B2 ≈ B1 > B0 | La mejora viene de **verificar y reintentar**, no del catálogo; el catálogo aportaría, a lo sumo, seguridad (H6) y costo (H4). |
| B1 ≥ B2 en éxito | Un LLM con buen arnés de verificación alcanza al método restringido; el valor del catálogo se reduce a garantías de seguridad y auditoría. |
| B2 ≈ B1 ≈ B0 | La suite es fácil para este modelo; es una limitación de la suite. |

Todos son resultados publicables. Ninguno obliga a cambiar el alcance.

## 7. Amenazas a la validez

Resumen; el detalle y las mitigaciones están en [alcance.md §6](alcance.md#6-amenazas-a-la-validez-se-declaran-en-el-informe).

- Prompts y referencias escritos por el autor del sistema (sesgo del autor) → preregistro y revisión del asesor.
- El catálogo se diseñó pensando en esta suite → el grupo C y los pedidos parametrizados buscan mostrar el límite.
- Un modelo, un equipo, un SO, un dominio → no generaliza; un modelo secundario acota solo la dependencia del modelo.
- B0 y B1 tienen más privilegios que B2 → se declara; no favorece a vmforge.
- Los checks los define el mismo autor del sistema → el contrato es el mismo para todos los brazos y está publicado.

## 8. Estado de cada hipótesis

| Hipótesis | Datos | Veredicto |
|---|---|---|
| H1 | ninguno | no evaluada |
| H2 | ninguno | no evaluada |
| H3 | ninguno | no evaluada |
| H4 | ninguno | no evaluada |
| H5 | ninguno | no evaluada |
| H6 | ninguno | no evaluada |

Esta tabla se actualiza solo cuando existan resultados archivados en [`resultados/`](resultados/).

## 9. Evidencia previa (no contrasta ninguna hipótesis)

Antes de la evaluación existe evidencia de **ingeniería**, no de contraste: el sistema construyó y verificó con VMs
reales un servidor web con TLS y Docker, un laboratorio de monitoreo (3 VMs) y un clúster k3s (3 VMs), y la
verificación independiente descubrió defectos reales (documentados en el [informe](informe-asesor.md), §6.1).
Eso muestra que el método **funciona**, no que sea **mejor** que la alternativa; esa es la pregunta que el diseño experimental deja formulada.
