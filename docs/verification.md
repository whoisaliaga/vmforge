# Contrato de verificación (`docs/verification.md`)

**Estado:** v1 (vigente) + extensión v2 en §8 (propuesta, ADR-0030) · 2026-12-19

## 1. Qué significa "verificada"

Una imagen está **verificada** cuando *todos* los checks derivados de su VMSpec pasan en una VM real
arrancada desde esa imagen. Los checks son función de la intención (VMSpec) y del estado observado;
no dependen del camino de generación y son **los mismos** para los dos brazos de evaluación (ADR-0005).

Cada check produce: `id`, `kind`, `expected`, `observed`, `passed`. Un fallo es un registro estructurado
(qué se esperaba vs qué se observó); eso es lo que el bucle de corrección le devuelve al modelo (ADR-0007).
`verified = todos los checks pasan`. Si la VM no alcanza readiness o no se puede conectar por SSH, es un
**fallo de build**, no un resultado de check.

## 2. Derivación: de la VMSpec a los checks

| Campo de VMSpec | Check | Regla |
|---|---|---|
| `packages[]` | `pkg.<name>` | `dpkg-query -W -f='${Status}' <name>` = `install ok installed` |
| `users[].name` | `user.<name>.exists` | `id <name>` ok |
| `users[].ssh_keys` | `user.<name>.keys` | cada clave pública declarada está en `~/.ssh/authorized_keys` |
| `users[].sudo` | `user.<name>.sudo` | `sudo: true` → en grupo `sudo`; `sudo: false` → no está |
| `users[].name` | `user.<name>.key_login` | login SSH por llave como `<name>` funciona |
| `services[]` | `svc.<unit>` | `systemctl is-active <unit>` = `active` |
| `firewall.default` | `fw.default_deny` | un socket temporal no declarado es inalcanzable desde el host |
| `firewall.allow[]` | `fw.allow.<proto>/<port>` | el puerto declarado es alcanzable desde el host |
| `firewall.allow[]` | `port.<proto>/<port>.listen` | hay listener en una dirección no-loopback |
| (ninguno) | `port.undeclared` | ningún socket no-loopback fuera de declarados ∪ allowlist base |
| (política SSH) | `ssh.password_auth_off` | autenticación por contraseña rechazada |
| (política SSH) | `ssh.root_login_off` | login SSH como root rechazado |
| `network.interfaces[]` | `net.<iface>.up` | el enlace existe y está up |
| `network.interfaces[]` | `net.<iface>.addr` | `dhcp` → tiene dirección; `static` → la dirección declarada está presente |

Notas:

- Los nombres de `services[]` mapean a unidades systemd (`nginx` → `nginx.service`).
- `users[].ssh_keys` es opcional; si está presente, el esquema exige líneas de clave pública válidas
  (nada de placeholders como `<clave pública>`).
- "Puerto declarado" = entrada de `firewall.allow` (ADR-0014).

## 3. Puertos: semántica (ADR-0003 + ADR-0014)

- **Declarado** = entrada de `firewall.allow`. Debe: (a) estar escuchando en una dirección no-loopback y
  (b) ser alcanzable desde el host. Exponer un puerto sin nada que lo sirva es un fallo: si lo declarás,
  algo tiene que atenderlo.
- **Loopback fuera de alcance**: sockets en `127.0.0.0/8` o `::1` se ignoran en el check de no declarados.
- **Allowlist base** (medida en el spike T1: Ubuntu 24.04 cloud + cloud-init 26.2), como datos, versionada
  y registrada en el manifest:

  ```
  tcp/22   any       sshd (0.0.0.0, [::])
  tcp/53   loopback  systemd-resolved (127.0.0.53, 127.0.0.54)
  udp/53   loopback  systemd-resolved
  ```

  Un listener no-loopback que no esté en declarados ∪ allowlist base es un fallo **solo si persiste en 5
  observaciones consecutivas separadas por 1 s** (ADR-0033): los sockets UDP efímeros de vida < 1 s que crean
  algunos servicios (medido en k3s) no cuentan.
- **Derivada de la spec (ADR-0020):** si la spec declara al menos una interfaz `dhcp`, se tolera también
  `udp/68` no-loopback (cliente DHCP de systemd-networkd). Sin DHCP declarado, `udp/68` es no declarado.
- Esto implementa S6 ("Puertos declarados escuchan, y los no declarados no") sin convertir servicios del
  sistema en falsos positivos (ADR-0003).

## 4. Cómo se observa (mecánica v1)

- El arnés se conecta por llave SSH como un **usuario declarado** de la spec. vmforge genera un **par de claves
  de build efímero** por build (ed25519) e inyecta la pública en el `authorized_keys` de cada usuario declarado
  (ADR-0013). La privada no entra en la imagen; su fingerprint va al manifest.
- Observaciones **sin privilegios** (la spec puede dar `sudo: false`; no se necesita root):
  - `dpkg-query`, `id`, `id -nG`, `systemctl is-active`, `ss -tln` / `ss -uln` sin `-p`, `ip -j link` / `ip -j addr`.
  - Política SSH **por comportamiento desde el arnés**: intentar contraseña → debe ser rechazada; intentar
    login root → debe ser rechazado; login por llave como cada usuario declarado → debe funcionar.
  - Firewall **por comportamiento desde el host** a través de `hostfwd` de QEMU: cada puerto declarado y
    permitido debe ser alcanzable; para el default-deny el arnés abre un socket temporal no declarado en un
    puerto de una lista fija **por debajo del rango efímero** (`32767…32764`, ADR-0033) que envía un banner conocido, y lo da por inalcanzable si el banner no llega
    (timeout/EOF/banner incorrecto). El connect solo no sirve: hostfwd acepta el TCP aunque el guest bloquee
    (ADR-0022).
  - El nombre de interfaz declarado se impone con Netplan `match` por MAC de QEMU + `set-name` (ADR-0021).
- **No se consulta estado privilegiado** (`sshd -T`, `ufw status`): exigirían root. El comportamiento prueba
  el efecto, no el texto de la configuración (ADR-0012).

## 5. Los dos brazos de evaluación (ADR-0005)

- **Brazo vmforge**: prompt → VMSpec → política → build → boot → checks (hasta 3 reintentos, ADR-0007).
- **Brazo base**: prompt → script del LLM → ejecutado en una VM → **los mismos** checks.
- Métrica: fracción de prompts con imagen **verificablemente correcta**, por prompt y global.
- El mismo contrato y el mismo arnés en ambos brazos; no hay checks "para uno".

## 6. Formato de resultado de un check (manifest)

```json
{
  "id": "port.tcp/443.listen",
  "kind": "port",
  "expected": "tcp/443 escuchando en dirección no-loopback",
  "observed": "sin listener",
  "passed": false
}
```

El manifest registra: spec final, allowlist base usada, fingerprint de la clave de build, lista completa de
checks con `expected`/`observed`, y el veredicto `verified`.

## 7. Re-ejecución offline

`vmforge verify <imagen>` vuelve a correr los checks contra la spec registrada en el manifest **sin llamar
al LLM** (ADR-0006). Requiere la imagen y la spec registradas.

Observa la imagen **tal como se entregó** (ADR-0032): arranca un overlay nuevo con un seed de solo acceso (usuarios,
clave nueva, red e intérprete); **no** reinstala paquetes ni vuelve a aplicar el firewall. Lo que no quedó
persistido en la imagen aparece como check fallido. Desde el ADR-0032 (punto 3) **todo build termina con ese mismo
arranque as-built** de la imagen aplanada y `verified` exige ambos resultados (VM viva y imagen entregada); el manifest
guarda los checks as-built aparte (`as_built_checks`, `as_built_verified`).

## 8. Extensión v2: roles, topologías y checks entre nodos

**Estado:** propuesta (ADR-0030) · se acepta al implementar V8 · los IDs y semánticas de §1–§7 **no cambian**.

### 8.1 Qué no cambia

- «Verificada» = todos los checks derivados de la intención pasan en VMs reales; mismo arnés para los dos
  brazos de evaluación (ADR-0005).
- Todo check es `{id, kind, expected, observed, passed}`.
- Observación **sin privilegios** y por comportamiento (ADR-0012); el motivo de un fallo de instalación se lee
  de un marcador legible (`/var/lib/vmforge/actions.failed`), no de logs privilegiados (hallazgo del spike V2).
- Readiness y fallo de build son categorías distintas de «check fallido».

### 8.2 De la Topology y los roles a los checks

| Origen | Check | ID | Regla |
|---|---|---|---|
| Cada nodo expandido | los 14 checks de v1 | `<nodo>/<id v1>` | La spec del nodo = parámetros + lo que declara su rol (paquetes, servicios, `expose`) |
| `role.checks[]` | `systemd_active` | `<nodo>/role.<rol>.systemd.<unit>` | `systemctl is-active` = `active` |
| `role.checks[]` | `tcp_listen` | `<nodo>/role.<rol>.listen.<port>` | listener no-loopback en el puerto |
| `role.checks[]` | `http_get` | `<nodo>/role.<rol>.http.<port><path>` | `GET` fijo; estado en la lista esperada |
| `role.checks[]` | `file_sha256` | `<nodo>/role.<rol>.file.<ruta>` | el hash de la ruta coincide con el del catálogo |
| `role.checks[]` | `cluster_members` | `<nodo>/role.<rol>.cluster` | plantilla fija del rol con parámetros tipados |
| `requires/provides` | `reach` | `reach.<origen>-><destino>:<proto>/<puerto>` | conexión TCP **desde** el nodo origen **hacia** la IP del destino por la red virtual |
| `attach` | `net.<nodo>.<red>.addr` | `<nodo>/net.<red>.addr` | la NIC de la red tiene la IP estática asignada |
| Cada nodo | default-deny | `<nodo>/fw.default_deny` | probe con banner (ADR-0022); entre nodos, hacia un puerto efímero no declarado |

Notas:

- **Compatibilidad**: una spec de una sola VM (v1) conserva sus IDs **sin prefijo de nodo**. El prefijo solo
  existe en topologías.
- Los `expose` de un rol son los «puertos declarados» de ese nodo (misma semántica que ADR-0014); la allowlist
  base y la regla de `udp/68` (ADR-0020) se aplican por nodo.
- `reach` solo cubre TCP. Para UDP se verifica el listener del destino (`tcp_listen` análogo), no el
  alcance: una conexión UDP no prueba nada (limitación documentada, igual que en v1).
- Los comandos de observación dentro de un nodo son **plantillas fijas** con argumentos tipados (IP validada,
  puerto entero); nunca texto libre de la spec ni del rol.

### 8.3 Readiness y orden de arranque

- Un nodo está listo cuando existe `boot-finished` **y** el marcador de acciones (`actions.ok`) si tiene
  acciones (nota en ADR-0002, ADR-0026). `actions.failed` es error de build con el nodo y el motivo.
- El timeout duro de `WaitReady` es configurable y por defecto de 300 s (tiempos medidos: 10–28 s por nodo; ADR-0033).
- La topología está lista cuando todos sus nodos lo están dentro del timeout duro. Si no, es **fallo de
  build** nombrando al nodo, no un check fallido.
- El orden sale de `requires/provides` (orden topológico); los nodos independientes arrancan en paralelo hasta
  el máximo de concurrencia permitido por el presupuesto del host (ADR-0029).
- Antes de bootear, el **presupuesto de recursos** (suma de la topología contra el host) es una compuerta de
  política: si no entra, se rechaza con el faltante explícito y no se gasta un boot.

### 8.4 Definición de «verificada» para topologías

`verified = todos los checks por nodo pasan ∧ todos los checks entre nodos pasan`.

- Nodo no listo o presupuesto insuficiente → **fallo de build/política**, no check fallido.
- `report_unsupported` (ADR-0031) no es verificada ni fallida: es «no soportado», con su propia métrica.
- Un fallo que ningún cambio de spec/topología puede corregir (por ejemplo, el catálogo no tiene un rol con
  TLS, ver el hallazgo D7) no debería consumir reintentos del LLM: el bucle debe distinguirlo.

### 8.5 Manifest por topología (`version: 2`)

```json
{
  "version": 2,
  "prompt": "…", "model": "…", "usage": {"tokens_in": 0, "tokens_out": 0, "cache_tokens": 0}, "cost_usd": 0,
  "topology": { "name": "…", "nodes": ["…"], "networks": ["…"] },
  "catalog": [ { "role": "…", "version": 1, "tier": "curated",
                 "sources": [ { "id": "…", "sha256": "…" } ] } ],
  "network": { "backend": "l2-repeater" },
  "nodes": [ { "name": "…", "image": "…", "image_sha256": "…", "base": {"name": "…", "sha256": "…"},
               "packages": [ {"package": "…", "version": "…"} ],
               "actions_marker": "ok", "checks": [ ] } ],
  "cross_node_checks": [ ],
  "retries": 0, "verified": true,
  "timings": { "total": 0, "build": 0, "boot": 0, "verify": 0 },
  "build_key_fingerprint": "…"
}
```

- Los manifests `version: 1` siguen siendo válidos; `verify` y `manifest` distinguen por `version`.
- El manifest nombra el rol, su versión, su tier y las **fuentes pinneadas** realmente desplegadas.
- Layout de salida de una topología: un directorio `<salida>/<topología>/` con `<nodo>.qcow2` por nodo y su
  `manifest.json`. El layout de una sola VM no cambia. Las imágenes usan el mismo qcow2 que v1; la compresión
  `zstd` es una opción (`CompressImages`, apagada por defecto) para salidas en discos chicos o en RAM.
- Cada nodo se verifica con los checks v1 prefijados, sus checks de rol, el check `net.<nombre>.addr` de cada NIC de
  topología y, al final, los `reach` entre nodos. `provides` declara el puerto con `via`.

### 8.6 Re-ejecución offline

`vmforge verify` sobre una topología vuelve a arrancar **todos** los nodos desde sus imágenes (overlays
nuevos, clave nueva), reconstruye la red y repite los checks sin llamar al LLM (ADR-0006). Requiere el
directorio completo de la topología.

### 8.7 Evaluación v2: pregunta abierta para V11

La línea base de ADR-0019 («el mismo LLM genera un script») no es directa con varias VMs: sin nombres de nodo,
el arnés no sabe a qué VM asignar cada script. Propuesta a decidir en V11: el arnés levanta las VMs stock con
los nombres/IP/redes de la topología de referencia, y el brazo base recibe esa infraestructura como dato (la
misma información que un usuario daría) y devuelve un script por nodo. Se documentará con un ADR antes de
implementarlo.

### 8.8 Límites honestos

- Un check es tan bueno como el catálogo que lo define: la salud real de un clúster solo se prueba donde un rol
  aporta una plantilla de check revisada; lo demás se reporta como **no verificado**.
- Los checks de TLS/certificados y de rendimiento no existen todavía.
- La verificación sigue siendo de comportamiento observable; no es una simulación ni un gemelo digital.
