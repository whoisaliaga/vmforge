# Contrato de verificación (`docs/verification.md`)

**Estado:** v1 · 2026-12-19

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

  Un listener no-loopback que no esté en declarados ∪ allowlist base es un fallo.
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
    puerto efímero de la VM que envía un banner conocido, y lo da por inalcanzable si el banner no llega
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
