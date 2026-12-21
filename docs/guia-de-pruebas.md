# Guía de pruebas de vmforge

**Estado:** 2026-12-20 · todo lo de esta guía fue verificado con VMs reales (QEMU/KVM) salvo lo marcado como no incluido.

## 0. Preparación (una vez)

```bash
cd ~/Desktop/gira-iso
go build -o vmforge ./cmd/vmforge
export VMFORGE_CACHE_DIR=/var/tmp/vmforge-cache   # caché de la imagen base (607 MB, SHA-256 fijado)
export TMPDIR=/var/tmp                             # /tmp es RAM y se vacía al reiniciar
mkdir -p /var/tmp/prueba && cd /var/tmp/prueba     # las imágenes se guardan en el directorio actual
V=~/Desktop/gira-iso/vmforge; E=~/Desktop/gira-iso/examples
```

Requisitos: KVM (`/dev/kvm`), `qemu-system-x86_64`, `qemu-img`, ~10 GB libres de RAM y espacio en disco
(una imagen de 10 GB ocupa ~2 GB reales; un laboratorio de 3 nodos, ~6 GB). Con el equipo enchufado y sin suspensión.

## 1. Sin API (solo QEMU/KVM)

| Qué probar | Comando | Resultado esperado (medido) |
|---|---|---|
| Tu ejemplo original (Nginx, Docker, usuario, solo 22 y 443) | `$V build --from $E/web-docker-tls.yaml` | `verified: true`, 23 checks + 23 as-built, ~70 s |
| Monitoreo (2 exporters + Prometheus) | `$V build --from $E/lab-monitoring.yaml` | 59 + 59 checks, ~105 s, ~2,5 GB de RAM |
| Kubernetes ligero (1 servidor + 2 agentes) | `$V build --from $E/lab-k3s.yaml` | 63 + 63 checks, ~130 s, ~4 GB de RAM |
| VM mínima | `$V build --from $E/smoke.yaml` | `verified: true`, ~55 s |

Después de cada `build`:

```bash
$V verify <directorio-o-imagen>     # re-verifica OFFLINE la imagen tal como se entregó
$V manifest <directorio-o-imagen>   # roles, hashes, checks, tiempos
```

`verified: true` significa que pasaron **la VM viva y la imagen entregada** (arranque as-built, ADR-0032).

## 2. Con la API (tu `LLM_API_KEY`)

```bash
set -a; source ~/Desktop/gira-iso/.env; set +a
$V spec  "Servidor Ubuntu con Nginx y un usuario deploy, firewall que permita solo 22 y 80"
$V build "Laboratorio con Prometheus que monitoree dos nodos con node-exporter"
$V build "Un clúster de OpenStack con tres nodos"      # debe responder «unsupported» y no construir nada
```

Cada comando imprime tokens y costo estimado en USD. Un pedido que ningún rol ni spec puede satisfacer termina
con `unsupported: <motivo>` y los roles más cercanos (exit 1, sin arrancar ninguna VM).
**Validado contra la API real (2026-12-20, ejecutado por el autor):** `spec` con el pedido «Servidor Ubuntu con Nginx y un usuario deploy, firewall que permita solo 22 y 80» devolvió una spec válida (2078 tokens de entrada, 484 de salida, USD 0,000482). Observación: el modelo añadió `sudo: true` aunque el pedido no lo mencionaba. **`build` completo con LLM real (2026-12-20, ejecutado por el autor):** el primer intento falló y destapó un defecto del sistema (ADR-0036: `sudo: true` no agregaba al usuario al grupo `sudo`); tras el arreglo, el mismo prompt terminó con `verified: true`, 16 + 16 checks y USD 0,000227.

## 3. Roles disponibles

`node-exporter`, `docker-host`, `nginx-tls`, `prometheus`, `k3s-server`, `k3s-agent`. **ONOS** (SDN) está
**no incluido en esta entrega**; ver el estado en `odd/tasks/vmforge-v2-topologias.md` (tarea V10b-3).

## 4. Límites conocidos (honestos)

- **k3s:** no hay prueba *sin privilegios* de que un agente se unió al clúster (haría falta `kubectl` privilegiado);
  la evidencia es conectividad `reach` al puerto 6443, servicios activos y los puertos de kubelet y flannel.
- **Prometheus:** ningún check asevera que los objetivos estén `up`; se prueba que ve a los exporters y que responde.
- **Certificado de `nginx-tls`:** autofirmado, apto para laboratorios.
- **Disco:** `disk_gb` se aplica desde el ADR-0033; antes se ignoraba.
- **Recursos:** el pico medido más alto (k3s, 3 VMs) fue ~4 GB de RAM sobre ~10 GB libres. ONOS es el candidato a exigir más.

## 5. Si algo falla

1. Guardá la salida completa del comando (cada check fallido muestra `expected` y `observed`).
2. Revisá `df -h /var/tmp` (espacio) y `free -m` (RAM).
3. Si la máquina se apagó a mitad de una corrida, repetí el comando: las construcciones no dejan estado a medias
   utilizable; limpiá el directorio de salida y volvé a ejecutarlo.
