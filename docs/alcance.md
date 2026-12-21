# Alcance del proyecto de investigación

**Estado:** definido · 2026-12-20 · decisiones tomadas por el agente por delegación expresa del autor; la
**pregunta de investigación fue aprobada por el autor**. Registro técnico: [ADR-0034](decisions/0034-alcance-y-estrategia-de-evaluacion.md).

> **Regla de control de cambios.** Todo lo que no esté en este documento queda fuera. Agregar o quitar algo exige
> un ADR nuevo y la aprobación del autor. Solo se aceptan sin trámite correcciones de defectos (con prueba) y la
> propia evaluación.

## 1. Pregunta de investigación (aprobada)

> **¿Puede un LLM, restringido a elegir y parametrizar roles de un catálogo curado, generar infraestructura
> verificable con una tasa de éxito y un costo mejores que generar scripts libres bajo el mismo arnés de
> verificación?**

### Hipótesis contrastables

| Id | Hipótesis | Se **refuta** si… |
|---|---|---|
| H1 | En pedidos de **topología** (multi-VM), el éxito total del brazo vmforge es **mayor** que el del brazo base | el éxito total de vmforge ≤ el de base |
| H2 | En pedidos de **una VM** (v1), vmforge **no es peor** que base en éxito total | vmforge es peor que base con intervalos de confianza que no se solapan |
| H3 | El **costo por imagen verificada** de vmforge no supera al de base | el costo por imagen verificada de vmforge es mayor |
| H4 | vmforge responde `unsupported` (sin construir nada) a los pedidos fuera del catálogo | responde con una topología o rechaza pedidos soportados |

Se informa el resultado **sea cual sea**. Una hipótesis refutada es un resultado válido y no cambia el alcance.

## 2. Qué se evalúa (y qué no)

- **Se evalúa:** el *método* (LLM restringido a un catálogo + verificación en VMs reales + reintentos acotados)
  frente a la alternativa (el mismo LLM escribiendo scripts libres, verificados con el mismo contrato).
- **No se evalúa:** la calidad de modelos distintos, ni otras plataformas, ni la usabilidad, ni el rendimiento
  de los servicios desplegados.

## 3. Alcance cerrado (dentro)

| Área | Contenido congelado |
|---|---|
| Producto | v1 (una VM) y v2 (topologías) tal como están en `main`: intérprete fijo, redes L2 sin root, verificación viva y as-built, manifest v1/v2 |
| **Catálogo** | **6 roles**: `node-exporter`, `docker-host`, `nginx-tls`, `prometheus`, `k3s-server`, `k3s-agent`. **No se agregan roles** |
| Sistema | Ubuntu 24.04 x86_64 sobre QEMU/KVM, un solo equipo de pruebas |
| Modelo | **Uno solo**: `deepseek-v4.1-flash-1214-economy`, precios 0,12 / 0,48 / 0,002 USD por millón de tokens |
| Evaluación | La descrita en la sección 4 y nada más |
| Entregables | Informe, repositorio público, tabla de resultados, guía de pruebas |

## 4. Diseño de la evaluación

### 4.1 Suite (40 prompts)

| Grupo | Prompts | Qué mide | Estado |
|---|---|---|---|
| A. Una VM | 30 (los existentes en `prompts/`) | H2 | hecho |
| B. Topología soportada | 7 nuevos | H1, H3 | **por construir (V11)** |
| C. Fuera de catálogo | 3 nuevos (p. ej. OpenStack, ONOS, base de datos replicada) | H4 | **por construir (V11)** |

Los 7 de topología cubren: exporters + Prometheus; web TLS + Docker; k3s 1+2; multi-rol en un nodo; secreto
compartido; red con varios nodos; un pedido con parámetros (puertos, CPUs). Cada uno lleva su **topología de
referencia** escrita por el autor (la intención operacionalizada, ADR-0019).

### 4.2 Brazos y contrato

- **Brazo vmforge:** `RunPlan` (LLM → spec/topología/`unsupported` → validación → build → verify, máx. 3 intentos).
- **Brazo base (una VM):** como el ADR-0019: el mismo LLM escribe un script bash, sin spec, tests ni reintentos.
- **Brazo base (topología):** el arnés levanta las VMs *stock* con los nombres, IP y redes de la topología de
  referencia y entrega esa infraestructura **como dato**; el LLM devuelve **un script por nodo** (ADR-0034).
- **Ambos brazos** se verifican con **los mismos checks** derivados de la referencia. El brazo base tiene un
  usuario privilegiado temporal solo en su VM; el brazo vmforge mantiene la verificación sin privilegios.

### 4.3 Repeticiones y estadística

- **3 repeticiones por prompt y brazo** (el LLM no es determinista).
- Se informan **proporciones con intervalo de confianza de Wilson al 95 %**. No se declara significancia
  estadística; se describe si los intervalos se solapan.
- Se registra el modelo, la fecha, el hash del commit y el equipo.

### 4.4 Métricas (cerradas)

| Rol | Métrica |
|---|---|
| **Primaria** | Éxito total (todos los checks pasan) |
| Secundarias | Éxito al primer intento · reintentos medios · **USD por imagen verificada** · tiempo total · `unsupported` correcto (grupo C) · violaciones de política bloqueadas |

No se añaden métricas después de ver los resultados.

### 4.5 Presupuesto (estimaciones, a reemplazar por mediciones del piloto)

| Concepto | Estimación | Cómo se acota |
|---|---|---|
| API | ≈ 4–5 USD en el peor caso (720 intentos × ~20 000 tokens a precios del modelo) | tope duro de **10 USD** que corta la corrida |
| Tiempo de equipo | ≈ 5–6 h de VMs reales (30×55 s y 7×130 s, ×2 brazos ×3 repeticiones, más reintentos) | corrida en tandas, equipo enchufado |
| Disco | ≈ 6 GB por topología, borrables tras cada prompt | limpieza automática entre prompts |

## 5. Fuera de alcance (lista cerrada)

ONOS y OpenStack · más roles curados · otros sistemas operativos o arquitecturas · nube pública · interfaz web o
TUI · historial en SQLite · laboratorios de seguridad con debilidades didácticas (v3) · prueba *sin privilegios* de
pertenencia al clúster k3s · check de objetivos `up` en Prometheus · comparación entre modelos · garantías de
seguridad o rendimiento de lo desplegado.

Todo esto se declara **trabajo futuro**, no deuda de esta entrega.

## 6. Amenazas a la validez (se declaran en el informe)

1. **Sesgo del autor:** los prompts y las referencias los escribe quien construyó el sistema. *Mitigación:*
   publicar prompts y referencias; pedir al asesor que revise 10 prompts al azar.
2. **Un modelo, un equipo, una base de SO:** no generaliza.
3. **Brazo base afinado por el autor:** su prompt puede ser más débil que el de un experto. *Mitigación:* el prompt
   del brazo base se escribe y congela **antes** de ver resultados.
4. **No determinismo:** se mide con 3 repeticiones y se acota con intervalos.
5. **Catálogo ≈ suite:** el catálogo se diseñó con estos casos en mente; el grupo C y los pedidos «parametrizados»
   buscan mostrar el límite.

## 7. Estrategia: fases y criterio de cierre

| Fase | Contenido | Salida | Quién |
|---|---|---|---|
| **F0** | Congelar alcance (este documento + ADR-0034) | documento aprobado por el autor | autor |
| **F1** | Construir V11: 10 prompts nuevos con referencia, brazo base multi-VM, repeticiones, tope de USD, tablas con IC | `go test ./...` verde con brazos falsos; sin tocar la API | agente |
| **F2** | **Piloto**: 1 repetición de 6 prompts (2 por grupo) con la API real | costos y tiempos *medidos*; ajustar solo el presupuesto, no el diseño | autor (su clave) + agente |
| **F3** | Corrida completa (40 prompts × 2 brazos × 3 repeticiones) | JSON y tabla crudos, archivados en `docs/resultados/` | autor |
| **F4** | Análisis, informe final, campos `[PENDIENTE]` completos | informe adoptado por el autor | agente + autor |

**El proyecto se da por cerrado cuando:** (a) F3 terminó con los 40 prompts y 3 repeticiones, o se documenta cuál
prompt no pudo correrse y por qué; (b) la tabla del informe sale de los JSON archivados; (c) cada hipótesis tiene
veredicto (confirmada o refutada); (d) no queda ningún `[PENDIENTE]` en `docs/informe-asesor.md`; (e) las
amenazas a la validez están declaradas.

## 8. Lo único que falta del autor

- **Fecha límite** de entrega `[PENDIENTE]`.
- **Correr F2 y F3 con su clave** (`LLM_API_KEY` solo existe en su terminal) y archivar los resultados.
- Aprobar este documento (F0).
