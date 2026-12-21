# Índice de la documentación

vmforge es **a la vez** un proyecto de investigación y un sistema de software. Esta es la guía para leer ambos.

## Si querés entender la investigación (en este orden)

| # | Documento | Para qué |
|---|---|---|
| 1 | [alcance.md](alcance.md) | Pregunta, diseño de la evaluación, lo que queda dentro y fuera, fases y criterio de cierre |
| 2 | [hipotesis.md](hipotesis.md) | Las seis hipótesis, sus definiciones operativas, el plan de análisis y cómo se leen los resultados |
| 3 | [decisions/0034](decisions/0034-alcance-y-estrategia-de-evaluacion.md) y [0035](decisions/0035-ablacion-de-tres-brazos-y-preregistro.md) | Por qué se decidió así (ablación de tres brazos, preregistro) |
| 4 | [resultados/](resultados/) | Datos crudos y tablas de la evaluación (vacío hasta que se corra) |
| 5 | [informe-asesor.md](informe-asesor.md) | Informe técnico de avance |

## Si querés entender o usar el sistema

| Documento | Para qué |
|---|---|
| [../README.md](../README.md) | Instalación, CLI, arquitectura y mapa de paquetes |
| [guia-de-pruebas.md](guia-de-pruebas.md) | Cómo probar cada ejemplo y qué resultado esperar |
| [verification.md](verification.md) | El contrato de verificación: qué se comprueba y cómo |
| [v2-universo-y-roles.md](v2-universo-y-roles.md) | Diseño de roles y topologías |
| [decisions/](decisions/README.md) | 37 ADR: cada decisión técnica con su contexto y alternativas |

## Cómo se relacionan

```
 pregunta ─▶ hipótesis ─▶ diseño de evaluación ─▶ resultados ─▶ informe
 (alcance)   (hipotesis)   (alcance + ADR-0035)    (resultados/)  (informe-asesor)
                                  ▲
                                  │ usa el mismo contrato de verificación
                           verification.md ◀── código (internal/verify, internal/eval)
```

## Convenciones

- La documentación está en español; el código, los tests y los YAML, en inglés.
- Un ADR no se reescribe: si una decisión cambia, se agrega otro que la reemplaza o enmienda.
- Las cifras del informe salen de mediciones registradas; lo que no se midió se declara como no registrado.
