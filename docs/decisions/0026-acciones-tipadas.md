# ADR-0026 — Acciones tipadas ejecutadas por un intérprete fijo (fail-closed)

**Estado:** aceptada · 2026-12-19 · evidencia: spike V2 · reemplaza la versión inicial de este ADR
(que compilaba cada acción a una entrada de `runcmd`) · extiende ADR-0015

## Contexto

Instalar ONOS, k3s o un servicio propio necesita más que `packages:`: descargar un archivo, verificarlo,
extraerlo, habilitar un servicio. ADR-0015 permite `runcmd` solo con plantillas fijas y valores tipados.
La propuesta inicial de este ADR compilaba cada acción a su propio `runcmd` en forma de lista.

## Evidencia (spike V2: 2 VMs, base Ubuntu 24.04 pinneada, artefacto real de 10,7 MB)

- **Un `runcmd` que falla NO detiene a los siguientes** (medido en ambas VMs: tras `sha256sum -c` fallido, el
  comando posterior corrió igual). Con `runcmd` por acción, un hash inválido **no frenaría la extracción** del
  archivo adulterado. Esa propuesta es insegura y queda descartada.
- **`boot-finished` aparece aunque la instalación falle** (presente en la VM con el hash alterado). El criterio
  de readiness del ADR-0002 no basta cuando hay acciones.
- Un **intérprete fijo** (Python de la biblioteca estándar, ya presente en la imagen porque cloud-init lo
  requiere; Python 3.12 en Ubuntu 24.04) **falla cerrado**: con el hash alterado no creó `/opt/node_exporter`,
  el servicio quedó `inactive` y dejó `/var/lib/vmforge/actions.failed` con
  `sha256 mismatch: expected 0809… got 6809…`. Con el hash correcto: verificó, extrajo, activó el servicio y
  `:9100/metrics` respondió.
- `cloud-init status` pasó a `error` con el fallo del intérprete (y a `degraded` por un fallo de `runcmd`
  deliberado), pero un marcador explícito es más claro y legible sin privilegios.
- El costo de la acción es bajo: VM lista a ~24,7 s de reloj, incluida la descarga de 10,7 MB y la extracción.

## Decisión

- Las acciones de **tiempo de ejecución** son **datos**, no comandos: un `actions.json` que el renderer escribe con
  `write_files`. Las ejecuta **un único intérprete fijo y revisado**, `vmforge-actions`, embebido en el binario de
  vmforge y escrito con `write_files`. `runcmd` contiene **una sola entrada fija** que lo invoca.
- Acciones de ejecución: `fetch_archive` (URL + sha256 + destino + `strip_components`), `git_checkout`
  (URL + commit SHA), `systemd_enable`, `user_create`, `firewall_allow`. Todo valor se valida con regex estrictas;
  la extracción usa `tarfile` con `filter="data"`; sin shell en ninguna parte.
- **Fail-closed y verificable**: la primera falla detiene la ejecución, escribe
  `/var/lib/vmforge/actions.failed` (motivo legible por un usuario sin privilegios) y sale con error; el éxito
  escribe `/var/lib/vmforge/actions.ok`.
- Lo que se puede resolver **en tiempo de render** sigue siendo declarativo de cloud-init: `packages:`, `users:`,
  `write_files:` (`write_template` se renderiza en el host, no es una acción de ejecución).
- La integridad la da el **pin** (sha256 o commit), no el host de origen (ver ADR-0027).

## Consecuencias

- Un único componente de ejecución para auditar (el intérprete), con pruebas unitarias y el smoke por rol.
- Una necesidad nueva se resuelve agregando una acción revisada al intérprete, no un escape de shell.
- Dependencia de Python 3 en la imagen: está garantizado en Ubuntu con cloud-init; otras distros se evalúan aparte.
- `firewall_allow` y los `ufw` de ADR-0015 hoy son `runcmd` con la semántica de «seguir tras fallo»; se migran al
  intérprete en V6 (los checks `fw.*` ya detectan el fallo, pero fallar cerrado es mejor).
- ADR-0002 se ajusta: con acciones, readiness exige además el marcador (ver nota en ese ADR).

## Alternativas descartadas

- **`runcmd` por acción (propuesta inicial)**: no falla cerrado (medido).
- **Encadenar con `&&` en un shell**: reintroduce shell y concatenación de texto.
- **Un binario estático propio en la imagen**: más robusto a largo plazo, pero exige compilar, firmar y entregar
  otro artefacto; el intérprete Python cumple hoy y se puede reemplazar sin cambiar el contrato de `actions.json`.
- **Ansible/Chef/Puppet**: dependencia pesada y superficie de ejecución mayor.
