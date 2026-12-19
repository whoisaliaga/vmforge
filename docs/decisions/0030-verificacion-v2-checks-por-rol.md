# ADR-0030 — Verificación v2: checks aportados por rol y checks entre nodos

**Estado:** aceptada · 2026-12-19 · evidencia: V8a (verify v2 puro) y V8b (3 VMs reales, 53 checks con `reach`) · extiende ADR-0003/0012/0014 y docs/verification.md

**Evidencia (V8b, VMs reales):** topología `lab` con 2 `node-exporter` + 1 `scraper`: 53 checks, `verified: true`, 1 m 17 s
(build 0,4 s, arranque 28 s, verificación 15,8 s); `reach.scraper->exporter-1:tcp/9100` y `reach.scraper->exporter-2:tcp/9100`
pasan; con un sha256 mal pinneado el build falla cerrado nombrando el nodo (`ErrActionsFailed`) en 13,5 s y no deja QEMU
ni manifest. Cambio de diseño respecto de la propuesta: `provides` indica el puerto por el que se ofrece (`via`).

## Contexto

En v1 los checks se derivan de campos fijos de la VMSpec. En v2 la intención está repartida: en la Topology
(nodos, redes) y en los roles (qué debe correr cada nodo y qué debe cumplirse entre nodos).

## Decisión

- El contrato no cambia: **checks derivados de la spec, observados en VMs reales, mismo arnés para ambos
  brazos de evaluación** (ADR-0005).
- Cada rol declara sus checks con **tipos cerrados** y parámetros tipados: `systemd_active`, `tcp_listen`,
  `http_get` (método GET fijo, estados esperados), `file_sha256`, `cluster_members` (plantilla fija del rol).
- **Cross-node**: `reach(from, to, proto/port)` se ejecuta *desde* el nodo origen hacia la IP del destino por la
  red virtual; `provides/requires` de los roles generan los checks automáticamente.
- Los checks de v1 por nodo (paquetes, usuarios, servicios, firewall, SSH) se siguen aplicando a cada nodo.
- El manifest pasa a ser **por topología**: lista de nodos con su imagen, su hash y sus checks.
- Observaciones sin privilegios y por comportamiento (ADR-0012) siguen siendo la regla.

## Consecuencias

- Agregar un rol agrega sus checks sin cambiar el motor; los tipos de check se amplían con revisión.
- Las pruebas cross-node cuestan un poco más de tiempo (SSH por nodo, probes entre nodos).

## Alternativas descartadas

- **Checks como comandos libres en la receta**: es ejecución arbitraria por otra puerta.
- **Verificar solo desde el host**: no prueba conectividad entre nodos, que es el punto de una topología.
