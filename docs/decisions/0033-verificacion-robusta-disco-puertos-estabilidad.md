# ADR-0033 — Verificación robusta: disco real, puertos sin colisión y listeners estables

**Estado:** aceptada · 2026-12-20 · evidencia: mediciones con VMs reales (k3s ×4 por la CLI, 4/4 y 6/6)

## Contexto

Al probar el laboratorio de k3s (1 servidor + 2 agentes) por la CLI aparecieron fallos intermitentes que
parecían timeouts. Medidos uno por uno resultaron ser tres causas distintas, una de ellas un defecto antiguo
del producto.

## Hallazgos medidos

1. **`disk_gb` nunca se aplicaba.** La VM arrancaba siempre con el disco de la imagen base (3,5 GiB virtuales,
   raíz de 2,4 GiB con 4,8 MB libres). k3s (binario de ~80 MB) llenaba el disco: `cloud-init` fallaba con
   `ENOSPC`, no escribía `boot-finished` y `WaitReady` esperaba hasta el timeout. Era intermitente porque
   dependía de cuánto se escribía justo en el límite.
2. **Colisión de puertos del anfitrión.** Dos asignadores independientes abrían un socket en `:0`, leían el
   puerto y lo cerraban; el núcleo podía devolver el mismo número dos veces. QEMU se negaba a arrancar
   (`Could not set up host forwarding rule`). Tasa medida del código viejo: **16 de 2000 construcciones
   (0,8 %)**; del nuevo: 0 de 2000.
3. **Sonda de firewall en el primer puerto efímero.** La sonda `default-deny` abría su socket temporal en
   `tcp/32768`, el primero del rango efímero (`32768–60999`, medido en las VMs), que un nodo ocupado puede
   tener ya tomado; el fallo de `bind` aparecía como un timeout genérico.
4. **Sockets UDP efímeros transitorios.** En k3s los únicos listeners no declarados fueron sockets UDP en
   `0.0.0.0:<puerto efímero>` presentes en 1 de 91 muestras (1 s entre muestras), nunca en dos consecutivas.
   No hay listeners estables fuera de los declarados o de la línea base.

## Decisión

1. `disk_gb` **se aplica**: el overlay de una construcción se agranda con `qemu-img resize` al tamaño pedido y
   `cloud-init` expande la partición. Nunca se reduce. La verificación as-built no redimensiona (observa la
   imagen tal como se entregó).
2. Los puertos del anfitrión salen de **un único asignador que mantiene abiertos los sockets elegidos** hasta
   justo antes de lanzar QEMU, con un conjunto de usados por construcción (TCP y UDP) y reintento. Una
   **aserción previa a QEMU** falla de forma explícita ante cualquier duplicado.
3. La sonda de firewall elige su puerto de una lista **por debajo del rango efímero** (`32767…32764`),
   verifica antes que no esté escuchando ni establecido en el guest, reintenta con el siguiente candidato y
   **distingue «puerto ocupado» de «timeout»** en el mensaje de error.
4. Un listener no declarado solo cuenta como fallo si **persiste en 5 observaciones consecutivas separadas por
   1 s** (~5 s), con salida temprana si desaparece. Los listeners declarados, de la línea base y de loopback
   no cambian. El margen sale del ciclo de vida medido (< 1 s).
5. El timeout de `WaitReady` es **configurable** y su valor por defecto sube a 300 s acotados (tiempos
   medidos: 10–28 s), sin volverse nunca ilimitado (ADR-0002).

## Consecuencias

- Las imágenes entregadas ahora tienen el tamaño virtual pedido (verificado: 10,0 GiB para `disk_gb: 10`).
  Un laboratorio de 3 nodos de 10 GB ocupa ~6 GB de disco por construcción.
- Si apareciera un listener lento pero legítimo, seguirá fallando tras ~5 s (correcto): se declara en el rol.
- No se ignora ningún puerto «en bloque»; cada regla sale de una medición.

## Evidencia

k3s por la CLI real: 6 de 6 (worker) + 4 de 4 (parent) con 63 checks vivos + 63 as-built cada una, 128–137 s;
imágenes de 10,0 GiB; regresiones v1, nginx durable, web con TLS, multi-rol, Prometheus y 3 VMs en verde.
