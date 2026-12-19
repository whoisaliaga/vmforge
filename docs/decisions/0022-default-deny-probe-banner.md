# ADR-0022 — Probe de default-deny por banner, no por connect

**Estado:** aceptada · 2026-12-19

## Contexto

Primer boot real (smoke T11): el arnés abre un socket temporal no declarado dentro de la VM y desde el host
comprueba si es alcanzable. QEMU user networking (`hostfwd`) **acepta el TCP del lado del host aunque el guest
bloquee** (ufw), así que un probe de «connect OK» daba falso positivo: `fw.default_deny` fallaba al revés.

## Decisión

El listener temporal del guest **envía un banner conocido** (por ejemplo `VMFORGE-DENY-PROBE <token>`).
Se considera alcanzable sólo si desde el host llega ese banner. Timeout, EOF o banner incorrecto = inalcanzable
(es decir, el firewall bloqueó la comunicación real).

## Consecuencias

- El probe de default-deny mide efecto real, no el handshake de QEMU.
- El harness lee del socket y compara con el token esperado; hay tests locales para banner correcto, incorrecto
  y ausente.

## Alternativas descartadas

- **Connect-only**: da falso positivo con hostfwd (ver Contexto).
- **Leer `ufw status`**: requiere root (ADR-0012).
