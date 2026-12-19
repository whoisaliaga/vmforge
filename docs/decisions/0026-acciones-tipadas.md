# ADR-0026 — Acciones tipadas: conjunto cerrado compilado a plantillas fijas

**Estado:** propuesta · 2026-12-19 · extiende ADR-0015

## Contexto

Instalar ONOS, k3s o un servicio propio necesita más que `packages:`: descargar un archivo, extraerlo,
escribir una configuración, habilitar un servicio. ADR-0015 permite `runcmd` solo con plantillas fijas y valores
tipados (puerto entero, proto enum). Hay que generalizarlo sin abrir shell libre.

## Decisión

Los roles solo pueden usar un **conjunto cerrado de acciones**, implementado en Go y revisado:

`apt_install`, `apt_repo` (URL + huella de clave), `fetch_archive` (URL + sha256), `git_checkout`
(URL + commit SHA), `write_template` (plantilla del catálogo + parámetros tipados), `systemd_enable`,
`user_create`, `firewall_allow`.

- Cada acción tiene **plantilla fija** y parámetros con validación estricta (regex de ruta, URL contra allowlist
  de hosts, sha256 hexadecimal de 64 caracteres, SHA de commit de 40/64 hex).
- El renderer emite `runcmd` en **forma de lista** (argv; cloud-init la cita), nunca concatenando texto libre.
- Las plantillas de archivos (`write_template`) viven en el catálogo; los parámetros se escapan por contexto.
- Nada de la spec ni del rol llega a un shell como string libre; hay tests que lo verifican (como en T4).

## Consecuencias

- La superficie de ejecución es auditable: son N acciones, no N scripts.
- Una necesidad que ninguna acción cubre se resuelve **agregando una acción revisada**, no un escape de shell.
- Mantiene vigente S5 («sin comandos arbitrarios ni scripts libres en la spec»).

## Alternativas descartadas

- **Campo `script:` en el rol**: es el `runcmd` libre que ADR-0004/0015 evitan.
- **Ansible/Chef/Puppet**: dependencia pesada y superficie de ejecución mayor que un conjunto cerrado propio.
