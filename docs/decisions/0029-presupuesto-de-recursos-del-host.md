# ADR-0029 — Presupuesto de recursos del host para topologías

**Estado:** aceptada · 2026-12-19 · implementada en V5 (`policy.CheckTopology`, `ReadHost`) y usada como compuerta previa en V8b
(`RunTopology`). Verificada con tests unitarios (cada límite, mensajes requerido-vs-disponible); los smokes con VM inyectan un
host fijo para no depender de la RAM libre de la máquina de pruebas.

## Contexto

La política de v1 limita una VM. Una topología multiplica recursos: medido hoy, el host tiene 16 CPUs y 14 GB de
RAM (≈9 GB disponibles). Un OpenStack o un clúster de 6+ nodos de 2 GB no entra, y descubrirlo a mitad del
build desperdicia minutos de boot y de tokens.

## Decisión

- `policy` valida la **suma** de la topología: CPUs, memoria y disco totales, además del límite por nodo.
- Antes de bootear se compara contra el host (`MemAvailable`, `nproc`, espacio libre en el directorio de
  trabajo) con un margen de seguridad configurable. Si no entra: **rechazo previo** con el faltante explícito.
- Concurrencia de arranque limitada (los nodos pueden arrancar en paralelo hasta un máximo configurable).
- El mensaje de rechazo también va al LLM como feedback de política (ADR-0018) para que reduzca nodos/recursos.

## Consecuencias

- Falla temprano y barato; el usuario ve «necesitas X GB, hay Y».
- La capacidad real del host es parte de la validación, no solo del esquema.

## Alternativas descartadas

- **Dejar que QEMU falle por OOM**: desperdicia el boot y puede degradar el host.
- **Límites fijos independientes del host**: o sobran o no protegen.
