# Decisiones técnicas (ADR)

Registro de las decisiones de arquitectura del proyecto (*Architecture Decision Records*).
Cada archivo documenta una decisión: el contexto que la motivó, qué se eligió y qué consecuencias trae.

## Índice

| ADR | Decisión | Estado |
|---|---|---|
| [0001](0001-spike-de-riesgo.md) | Spike de riesgo primero; contrato antes que código | aceptada |
| [0002](0002-readiness-por-centinela.md) | Readiness por centinela de cloud-init | aceptada |
| [0003](0003-verificacion-de-puertos.md) | Semántica de verificación de puertos | aceptada |
| [0004](0004-render-sin-shell.md) | Renderer declarativo, cero shell | aceptada |
| [0005](0005-linea-base-con-el-mismo-arnes.md) | Línea base con el mismo arnés | aceptada |
| [0006](0006-reproducible-honesto.md) | "Reproducible" = auditable y re-ejecutable | aceptada |
| [0007](0007-bucle-de-correccion-acotado.md) | Bucle de corrección acotado | aceptada |
| [0008](0008-alcance-v1.md) | Alcance v1: v2/v3 fuera | aceptada (v2 superada por ADR-0025…0033; v3 sigue fuera) |
| [0009](0009-llm-tras-interfaz.md) | LLM tras interfaz `SpecGenerator` | aceptada |
| [0010](0010-un-solo-test-de-integracion.md) | Un solo test de integración (smoke) | aceptada |
| [0011](0011-semilla-iso9660-cidata.md) | Semilla cloud-init: ISO9660 `CIDATA` generado por vmforge | aceptada |
| [0012](0012-verificacion-sin-privilegios.md) | Verificación sin privilegios, por comportamiento | aceptada |
| [0013](0013-clave-de-build-efimera.md) | Clave de build efímera | aceptada |
| [0014](0014-puertos-declarados.md) | "Puerto declarado" = `firewall.allow`; allowlist base medida | aceptada |
| [0015](0015-plantillas-fijas-runcmd-acotado.md) | Plantillas fijas del renderer: `runcmd` acotado | aceptada (reemplaza cláusula de 0004) |
| [0016](0016-imagen-base-pineada.md) | Imagen base pineada a URL fechada + caché SHA-256 | aceptada |
| [0017](0017-spec-requiere-usuario.md) | La VMSpec debe declarar al menos un usuario | aceptada |
| [0018](0018-bucle-correccion-semantica.md) | Bucle de corrección: 3 intentos totales | aceptada |
| [0019](0019-evaluacion-suite-referencia.md) | Evaluación: suite con spec de referencia, ambos brazos bajo el mismo contrato | aceptada |
| [0020](0020-udp68-dhcp-condicional.md) | Listener DHCP `udp/68` permitido sólo si la spec declara DHCP | aceptada |
| [0021](0021-iface-match-mac-setname.md) | Nombre de interfaz: `match` por MAC de QEMU + `set-name` | aceptada |
| [0022](0022-default-deny-probe-banner.md) | Probe de default-deny por banner, no por connect | aceptada |
| [0023](0023-proveedor-llmapi-openai-compatible.md) | Proveedor LLM `llmapi` OpenAI-compatible, modelo `deepseek-v4.1-flash-1214-economy` | aceptada |
| [0024](0024-precios-costos-visibles.md) | Precios y costo visibles (tokens y USD) | aceptada |
| [0025](0025-catalogo-de-roles-como-datos.md) | Catálogo de roles como datos; el LLM elige y parametriza | aceptada (T0/T1) |
| [0026](0026-acciones-tipadas.md) | Acciones tipadas ejecutadas por un intérprete fijo (fail-closed) | aceptada (spike V2) |
| [0027](0027-fuentes-externas-pinneadas.md) | Fuentes externas pinneadas y despliegue de repositorios | aceptada (solo modo A) |
| [0028](0028-redes-multi-vm-sin-root.md) | Redes multi-VM sin privilegios: repetidor L2 en Go sobre `dgram` de QEMU | aceptada (spike V1) |
| [0029](0029-presupuesto-de-recursos-del-host.md) | Presupuesto de recursos del host para topologías | aceptada (V5/V8b) |
| [0030](0030-verificacion-v2-checks-por-rol.md) | Verificación v2: checks por rol y entre nodos | aceptada (V8a/V8b) |
| [0031](0031-llm-catalogo-y-report-unsupported.md) | LLM: catálogo en el prompt, `submit_topology`, `report_unsupported` | aceptada (V9) |
| [0032](0032-durabilidad-y-verificacion-as-built.md) | Durabilidad (`sync`) y verificación as-built obligatoria; `verified` exige VM viva e imagen entregada | aceptada |
| [0033](0033-verificacion-robusta-disco-puertos-estabilidad.md) | Verificación robusta: `disk_gb` aplicado, puertos sin colisión, sonda default-deny bajo el rango efímero, listeners estables | aceptada |
| [0033](0033-verificacion-robusta-disco-puertos-estabilidad.md) | Verificación robusta: disco real, puertos sin colisión y listeners estables | aceptada |
| [0032](0032-durabilidad-y-verificacion-as-built.md) | Imágenes entregadas: `sync` y verificación «tal como salió» | aceptada (1-3; el 3 decidido por el usuario) |
| [0034](0034-alcance-y-estrategia-de-evaluacion.md) | Alcance cerrado (6 roles, 40 prompts, 1 modelo) y estrategia de evaluación con hipótesis y criterio de cierre | aceptada (enmendada por 0035) |
| [0035](0035-ablacion-de-tres-brazos-y-preregistro.md) | Ablación de tres brazos (base, base + bucle, vmforge), hipótesis H1–H6 y preregistro | aceptada |
| [0036](0036-sudo-implica-grupo-sudo.md) | `sudo: true` concede la capacidad (sudoers) y la pertenencia al grupo `sudo`; hallado con la API real | aceptada |
| [0037](0037-alcance-de-la-entrega.md) | Alcance de la entrega: sistema + diseño experimental; la ejecución de la evaluación es la siguiente etapa | aceptada |

## Cómo leer un ADR

- **Contexto**: qué problema o incertidumbre motivó la decisión.
- **Decisión**: qué se hace.
- **Consecuencias**: qué se gana y qué se pierde.
- **Alternativas descartadas**: qué se evaluó y por qué no.

Un ADR no se reescribe cuando cambia la decisión: se agrega uno nuevo que la reemplaza.

**Nota sobre el ADR-0008:** fijó el alcance de la v1 y dejó la v2 fuera. Esa exclusión quedó superada por la v2 (ADR-0025 a 0033: catálogo de roles, topologías multi-VM y verificación entre nodos); la v3 (laboratorios de seguridad) sigue fuera de alcance.
