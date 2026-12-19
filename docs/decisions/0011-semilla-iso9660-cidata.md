# ADR-0011 — Semilla cloud-init: ISO9660 `CIDATA` generado por vmforge

**Estado:** aceptada · 2026-12-19

## Contexto

Hecho medido en el spike (T1):

- cloud-init `DataSourceNoCloud._get_devices` (cloud-init 26.2) sólo intersecta `TYPE=vfat` o `TYPE=iso9660`
  con `LABEL=cidata` (`LABEL_FATBOOT` para vfat). Un seed **ext4** con `LABEL=cidata` se **ignora en silencio**:
  la VM bootea como imagen stock.
- El host no tiene `cloud-localds` (cloud-image-utils) ni `genisoimage`/`mkisofs`/`xorriso`.
- Semilla **HTTP** (`-smbios 'type=1,serial=ds=nocloud-net;s=http://10.0.2.2:8000/'`): validada, readiness en
  **21.4 s** (reloj host, incluye arranque de QEMU). Añade servidor HTTP y depende de DHCP/red antes de leer la semilla.
- Semilla **ISO9660 mínimo** propio (`LABEL=CIDATA`, entradas `USER-DATA;1` y `META-DATA;1`): validada sobre
  overlay limpio, readiness en **13.0 s** (ssh auth 11.6 s), `cloud-init status: done`, hostname y usuario aplicados.

## Decisión

`internal/build` genera la semilla como **ISO9660 mínimo en Go puro** (sin `cloud-localds` ni herramientas ISO
externas), con label `CIDATA` y entradas `USER-DATA;1`/`META-DATA;1`; se adjunta como disco virtio
(`-drive file=seed.iso,format=raw,if=virtio`) y se fuerza NoCloud local con `-smbios type=1,serial=ds=nocloud`.
Cada build usa un **overlay qcow2 limpio** (`qemu-img create -b base.img -F qcow2 overlay.qcow2`).

## Consecuencias

- El binario es autosuficiente: no suma dependencias de host más allá de QEMU/KVM y `qemu-img`.
- La semilla está disponible en etapa `init-local`: no depende de la red; readiness más rápido y determinista.
- El seed es un artefacto pequeño y hasheable (entra en el manifest).
- Costo: mantener un writer ISO9660 mínimo (~100 líneas) con tests; el smoke test de integración lo valida de punta a punta.
- Gotcha documentado: reutilizar un overlay entre datasources distintos deja estado de cloud-init y puede romper
  servicios en el boot siguiente (`ssh.service` falló con overlay contaminado; con overlay limpio funciona).

## Alternativas descartadas

- **`cloud-localds` / cloud-image-utils**: dependencia extra de host, ausente en el entorno.
- **Seed HTTP `nocloud-net`**: validado, pero agrega servidor y depende de red; más lento y con más partes móviles.
- **Seed ext4 con `LABEL=cidata`**: ignorado por cloud-init (ver Contexto).
