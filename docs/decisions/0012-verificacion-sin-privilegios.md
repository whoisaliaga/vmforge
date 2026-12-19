# ADR-0012 — Verificación sin privilegios, por comportamiento

**Estado:** aceptada · 2026-12-19

## Contexto

La VMSpec ejemplo da `sudo: false` al usuario `deploy` (S4) y la política exige login root deshabilitado (S5).
Los chequeos clásicos que uno esperaría usar — `sshd -T`, `ufw status`, `ss -tlnp` — requieren root.
Agregar un usuario de verificación con `sudo` metería en la imagen un privilegiado que la spec no pidió,
y habilitar root contradice la política.

## Decisión

Todas las observaciones se hacen **por SSH como un usuario declarado, sin privilegios**:

- `dpkg-query`, `id`, `id -nG`, `systemctl is-active`, `ss -tln`/`ss -uln` (sin `-p`), `ip -j link`/`ip -j addr`.
- Política SSH **por comportamiento desde el arnés**: contraseña debe ser rechazada; login root debe ser
  rechazado; login por llave como cada usuario declarado debe funcionar.
- Firewall **por comportamiento desde el host** a través de `hostfwd` de QEMU: cada puerto declarado debe ser
  alcanzable; para el default-deny, el arnés abre un socket temporal no declarado en un puerto efímero de la
  VM y comprueba que desde el host no es alcanzable.

No se consulta estado privilegiado (`sshd -T`, `ufw status`).

## Consecuencias

- La imagen queda con exactamente los usuarios y permisos que pidió la spec.
- Se verifica el **efecto** (comportamiento observable), no el texto de la configuración: menos frágil ante
  cambios de versión de sshd/ufw.
- Costo: el check de default-deny necesita abrir un socket temporal dentro de la VM durante la verificación.

## Alternativas descartadas

- **`sshd -T` / `ufw status`**: requieren root; el spec puede no conceder sudo.
- **Usuario de verificación con sudo**: agrega un privilegiado no pedido a la imagen.
- **Habilitar root para verificar**: contradice la política del producto (S5).
