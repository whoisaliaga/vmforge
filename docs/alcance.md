# Alcance del proyecto de investigación

**Estado:** definido (versión 2) y **aprobado por el autor (F0 cumplida)** · 2026-12-20 · sin fecha límite fijada · decisiones tomadas por el agente por delegación expresa del autor;
la **pregunta de investigación fue aprobada por el autor**. Registro técnico:
[ADR-0034](decisions/0034-alcance-y-estrategia-de-evaluacion.md) y su enmienda
[ADR-0035](decisions/0035-ablacion-de-tres-brazos-y-preregistro.md).

> **Regla de control de cambios.** Todo lo que no esté en este documento queda fuera. Agregar o quitar algo exige
> un ADR nuevo y la aprobación del autor. Solo se aceptan sin trámite correcciones de defectos (con prueba) y la
> propia evaluación.

## 1. Pregunta de investigación (aprobada)

> **¿Puede un LLM, restringido a elegir y parametrizar roles de un catálogo curado, generar infraestructura
> verificable con una tasa de éxito y un costo mejores que generar scripts libres bajo el mismo arnés de
> verificación?**

### 1.1 Por qué hace falta una ablación

El sistema combina tres mecanismos: (a) el **catálogo** (el LLM no escribe comandos), (b) la **verificación en VMs
reales** y (c) los **reintentos con feedback** de esa verificación. Comparar vmforge contra «un script sin más» no
dice cuál mecanismo explica la diferencia, y la pregunta habla específicamente del catálogo. Por eso se miden
**tres brazos** que aíslan cada efecto:

| Brazo | (a) Catálogo | (b)+(c) Verificación y reintentos | Qué representa |
|---|---|---|---|
| **B0 — Base** | no | no | «pedirle un script al LLM» (ADR-0019) |
| **B1 — Base + bucle** | no | **sí** (mismo feedback `expected`/`observed`, mismo máximo de 3 intentos) | la alternativa **fuerte**: scripts libres bien verificados |
| **B2 — vmforge** | **sí** | **sí** | el método propuesto |

- **B2 contra B1** aísla el efecto del **catálogo** (lo que pregunta la investigación).
- **B1 contra B0** aísla el efecto de **verificar y reintentar**.
- **B2 contra B0** es la comparación «ingenua» y se informa, pero **no** es la conclusión principal.

### 1.2 Hipótesis contrastables (en orden de importancia)

| Id | Hipótesis | Se **refuta** si… |
|---|---|---|
| **H1** (principal) | En pedidos de **topología**, B2 tiene mayor éxito total que **B1** | éxito(B2) ≤ éxito(B1) |
| H2 | En pedidos de **una VM**, B2 **no es peor** que B1 | el intervalo de B2 queda por debajo del de B1 sin solaparse |
| H3 | **Verificar y reintentar** mejora el éxito: B1 > B0 (en ambos grupos) | éxito(B1) ≤ éxito(B0) |
| H4 | El **costo por imagen verificada** de B2 no supera al de B1 | USD/verificada(B2) > USD/verificada(B1) |
| H5 | B2 responde `unsupported` (sin construir) a los pedidos fuera del catálogo | construye algo para un pedido fuera del catálogo o rechaza uno soportado |
| H6 | B1 viola la política de seguridad **más** que B2 (el catálogo evita comandos peligrosos) | las violaciones de B1 ≤ las de B2 |

Se informa el resultado **sea cual sea**. Una hipótesis refutada es un resultado válido y no cambia el alcance.

### 1.3 Cómo se interpretan los resultados posibles (fijado antes de ver datos)

| Resultado | Lectura |
|---|---|
| B2 > B1 > B0 | El catálogo y la verificación aportan, cada uno por separado. Conclusión más fuerte. |
| B2 ≈ B1 > B0 | La mejora viene de **verificar y reintentar**, no del catálogo. El catálogo aporta, a lo sumo, seguridad (H6) y costo (H4). |
| B1 ≥ B2 en éxito | Un LLM con buen arnés de verificación alcanza al método restringido; el valor del catálogo se reduce a las garantías de seguridad y auditoría. |
| B2 ≈ B1 ≈ B0 | La tarea es fácil para este modelo con esta suite; limitación de la suite, a discutir. |

Todos son resultados publicables; ninguno obliga a cambiar el alcance.

## 2. Qué se evalúa (y qué no)

- **Se evalúa:** el *método* y la contribución separada de cada uno de sus mecanismos.
- **No se evalúa:** la calidad de otros modelos como objetivo principal, otras plataformas, la usabilidad ni el
  rendimiento de lo desplegado.

## 3. Alcance cerrado (dentro)

| Área | Contenido congelado |
|---|---|
| Producto | v1 y v2 tal como están en `main`: intérprete fijo, redes L2 sin root, verificación viva y as-built, manifest v1/v2 |
| **Catálogo** | **6 roles**: `node-exporter`, `docker-host`, `nginx-tls`, `prometheus`, `k3s-server`, `k3s-agent`. **No se agregan roles** |
| Sistema | Ubuntu 24.04 x86_64 sobre QEMU/KVM, un solo equipo de pruebas |
| Modelo principal | `deepseek-v4.1-flash-1214-economy` (0,12 / 0,48 / 0,002 USD por millón de tokens) |
| Modelo secundario | **Uno más**, solo para el grupo B (sección 4.5); resultado complementario |
| Evaluación | La descrita en la sección 4 y nada más |
| Entregables | Informe, repositorio público, tabla de resultados, guía de pruebas, datos crudos archivados |

## 4. Diseño de la evaluación

### 4.1 Suite (40 prompts)

| Grupo | Prompts | Hipótesis | Estado |
|---|---|---|---|
| A. Una VM | 30 (los existentes en `prompts/`) | H2, H3, H6 | hecho |
| B. Topología soportada | 7 nuevos | **H1**, H3, H4 | definido |
| C. Fuera de catálogo | 3 nuevos (p. ej. OpenStack, ONOS, base de datos replicada) | H5 | definido |

Los 7 de topología cubren: exporters + Prometheus; web TLS + Docker; k3s 1+2; multi-rol en un nodo; secreto
compartido; red con varios nodos; un pedido con parámetros (puertos, CPUs). Cada prompt lleva su **referencia**
escrita por el autor (la intención operacionalizada, ADR-0019).

### 4.2 Igualdad de condiciones entre brazos (para que la comparación sea justa)

- **Mismo modelo, misma temperatura por defecto, mismo prompt del usuario** en los tres brazos.
- **Mismo contrato de verificación:** todos se miden con los mismos checks derivados de la referencia.
- **Misma información de contexto:** en topologías, B0 y B1 reciben la infraestructura (nombres, IP, redes) **como
  dato**; el LLM devuelve **un script por nodo** (ADR-0034, punto 4).
- **Mismo presupuesto de intentos:** B1 y B2, máximo 3; B0, 1.
- **B1 recibe el mismo feedback** que B2 (`expected` y `observed` de cada check fallido), sin información extra.
- **B0 y B1 no reciben el catálogo** ni sus plantillas.
- **Privilegios:** B0 y B1 usan un usuario privilegiado temporal solo en su VM (un script arbitrario lo requiere);
  B2 mantiene la verificación sin privilegios. Se declara como asimetría a favor de B0/B1.
- **Los prompts de B0 y B1 se escriben y congelan antes de ver resultados**, con el mismo esfuerzo de redacción
  que el prompt de B2.

### 4.3 Repeticiones y estadística

- **3 repeticiones por prompt y brazo.**
- Proporciones con **intervalo de Wilson al 95 %**. Para comparar brazos pareados por prompt se informa además el
  número de prompts donde uno gana, el otro gana o empatan (**sin** declarar significancia estadística).
- Se registra modelo, fecha, hash del commit y equipo.

### 4.4 Métricas (cerradas)

| Rol | Métrica |
|---|---|
| **Primaria** | Éxito total (todos los checks pasan) |
| Secundarias | Éxito al primer intento · reintentos medios · **USD por imagen verificada** · tiempo total · `unsupported` correcto (grupo C) · **violaciones de política** (comandos o configuraciones que el contrato de seguridad rechaza) |

No se añaden métricas después de ver los resultados.

### 4.5 Modelo secundario (complementario, no obligatorio para el cierre)

Se repite **solo el grupo B** (7 prompts × 3 brazos × 3 repeticiones) con **un segundo modelo** elegido en la
fase F2 entre los disponibles en el proveedor, de capacidad distinta a la del principal. Responde si la ordenación
de los brazos **depende del modelo**. Si no se corre, se declara como limitación.

### 4.6 Preregistro (anti-sesgo)

Antes de la corrida completa (F3) se crea una **etiqueta de git `eval-prereg`** que congela: los 40 prompts y sus
referencias, los prompts de los tres brazos, las métricas, estas hipótesis y su criterio de refutación. Ningún
archivo de ese conjunto se modifica después de ver resultados; si hay un error, se corrige con un nuevo ADR y se
**informan ambas corridas**. Además, el asesor revisa **10 prompts elegidos al azar** y su referencia.

### 4.7 Presupuesto (estimaciones, a reemplazar por mediciones del piloto)

| Concepto | Estimación | Cómo se acota |
|---|---|---|
| API (modelo principal) | ≈ 5–6 USD en el peor caso (~780 intentos × ~20 000 tokens a los precios del modelo) | tope duro de **12 USD** que corta la corrida |
| API (modelo secundario) | ≈ 1–2 USD | tope propio de **3 USD** |
| Tiempo de equipo | ≈ 8–10 h de VMs reales en 3 brazos (grupo A: 30×~55 s; grupo B: 7×~130 s; ×3 brazos ×3 repeticiones, más reintentos) | corrida en tandas, equipo enchufado, reanudable |
| Disco | ≈ 6 GB por topología, borrables tras cada prompt | limpieza automática entre prompts |

## 5. Fuera de alcance (lista cerrada)

ONOS y OpenStack · más roles curados · otros sistemas operativos o arquitecturas · nube pública · interfaz web o
TUI · historial en SQLite · laboratorios de seguridad con debilidades didácticas (v3) · prueba *sin privilegios* de
pertenencia al clúster k3s · check de objetivos `up` en Prometheus · comparación sistemática entre muchos modelos ·
garantías de seguridad o rendimiento de lo desplegado · un experto humano como brazo de comparación.

Todo esto se declara **trabajo futuro**, no deuda de esta entrega.

## 6. Amenazas a la validez (se declaran en el informe)

| Amenaza | Tipo | Mitigación |
|---|---|---|
| Los prompts y las referencias los escribe quien construyó el sistema | interna / sesgo | preregistro (4.6); revisión por el asesor de 10 prompts al azar; publicar todo |
| El catálogo se diseñó pensando en esta suite | validez de constructo | el grupo C y los pedidos parametrizados buscan mostrar el límite; se declara que el éxito no se extrapola fuera del catálogo |
| Brazo base afinado por el autor | interna | prompts de B0/B1 congelados antes de ver resultados y con el mismo esfuerzo (4.2) |
| No determinismo del LLM | estadística | 3 repeticiones e intervalos de Wilson |
| Un equipo, una base de SO, un dominio (infraestructura Linux) | externa | se declara; el modelo secundario acota solo la dependencia del modelo |
| B0/B1 tienen más privilegios que B2 | interna (a favor de B0/B1) | se declara; no favorece a vmforge |
| Los checks los define el mismo autor que el sistema | constructo | el contrato de verificación es el mismo para todos los brazos y está documentado (`verification.md`) |
| La verificación mide comportamiento observable, no ausencia de vulnerabilidades | constructo | se declara; H6 solo cuenta violaciones detectables por la política |

## 7. Estrategia: fases y criterio de cierre

| Fase | Contenido | Salida | Quién |
|---|---|---|---|
| **F0** | Congelar alcance (este documento + ADR-0034/0035) | documento aprobado por el autor y revisado por el asesor | autor |
| **F1** | Construir V11: 10 prompts nuevos con referencia, **brazos B0, B1 y B2**, brazo multi-VM, repeticiones, tope de USD, tablas con IC | `go test ./...` verde con brazos falsos; sin tocar la API | agente |
| **F2** | **Piloto**: 1 repetición de 6 prompts (2 por grupo) × 3 brazos; elegir modelo secundario | costos y tiempos *medidos*; ajustar solo el presupuesto, no el diseño | autor (su clave) + agente |
| **F2b** | **Preregistro**: etiqueta `eval-prereg` | etiqueta creada y publicada | agente |
| **F3** | Corrida completa (40 prompts × 3 brazos × 3 repeticiones) y, si hay presupuesto, modelo secundario sobre el grupo B | JSON y tablas crudos en `docs/resultados/` | autor |
| **F4** | Análisis según las tablas de interpretación (1.3), informe final | informe adoptado por el autor | agente + autor |

**El proyecto se da por cerrado cuando:** (a) F3 terminó con los 40 prompts y 3 repeticiones por brazo, o se
documenta cuál no pudo correrse y por qué; (b) las tablas del informe salen de los JSON archivados; (c) cada
hipótesis H1–H6 tiene veredicto (confirmada o refutada); (d) el informe incluye la ablación B0/B1/B2 y la lectura
de la sección 1.3; (e) el informe incluye los resultados archivados; (f) las amenazas a la validez
están declaradas.

## 8. Alcance de esta entrega

Esta entrega incluye el **sistema** (v1 y v2, verificado con VMs reales) y el **diseño experimental completo**
(pregunta, brazos, hipótesis, métricas, plan de análisis, amenazas a la validez y preregistro). **La ejecución de
las fases F1 a F4 es la siguiente etapa del proyecto** y no forma parte de esta entrega: por eso la documentación
no afirma ningún resultado. Decisiones relacionadas: [ADR-0037](decisions/0037-alcance-de-la-entrega.md).

Para ejecutar la evaluación en el futuro se necesita la clave `LLM_API_KEY` en el entorno del autor (solo existe
en su terminal) y archivar los resultados en [`resultados/`](resultados/).
