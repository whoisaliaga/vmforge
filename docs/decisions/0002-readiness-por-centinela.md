# ADR-0002 — Readiness por centinela de cloud-init

**Estado:** aceptada · 2026-12-19 · **Nota (spike V2, ADR-0026):** cuando la spec o el rol tiene acciones,
`boot-finished` **no basta**: apareció aunque la instalación falló. Entonces `WaitReady` exige además el
marcador `/var/lib/vmforge/actions.ok` (listo), trata `actions.failed` como error de build con su motivo, y si no
aparece ninguno espera hasta el timeout duro. Sin acciones (specs de v1) el criterio no cambia.

## Contexto

Una VM cloud arranca en capas: kernel → systemd → sshd → cloud-init (config y final). Que `sshd` acepte conexiones
**no** significa que la máquina haya terminado de configurarse: cloud-init todavía puede estar creando usuarios,
instalando paquetes u escribiendo claves. Si el verificador corre en esa ventana, falla por una condición de carrera.

Medición del spike (Ubuntu 24.04 cloud + KVM): cloud-init terminó a los **11,5 s** de uptime del kernel.
La ventana entre "ssh responde" y "cloud-init terminó" existe y es no determinista.

## Decisión

La VM está lista cuando existe el centinela que escribe cloud-init al terminar su etapa final:

```
/var/lib/cloud/instance/boot-finished
```

comprobado por SSH, con **timeout duro** (p. ej. 120 s) que aborta el build con error si no aparece.
El runner expone `WaitReady(ctx)`; ningún paso posterior corre antes de esa señal.

## Consecuencias

- Elimina la fuente número uno de flakiness de los tests de verificación.
- El timeout duro evita builds colgados.
- Un fallo de readiness es un error de build, no un fallo de verificación (se distingue en el manifest).

## Alternativas descartadas

- **Esperar a que el puerto 22 responda**: insuficiente, es exactamente la ventana de carrera.
- **`sleep` fijo**: frágil en un sentido (si es corto) y lento en el otro (si es largo).
- **`cloud-init status --wait` por SSH**: válido pero más lento y requiere que `cloud-init` esté en el PATH remoto;
  el centinela es un simple `test -f` y refleja el mismo estado.
