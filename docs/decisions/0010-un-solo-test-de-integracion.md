# ADR-0010 — Un solo test de integración (smoke)

**Estado:** aceptada · 2026-12-19

## Contexto

El sistema sólo se prueba de verdad booteando una VM, pero un boot tarda decenas de segundos (medido: cloud-init
~11,5 s en el spike, más el arranque del kernel/QEMU). Una suite con muchos tests de integración sería lenta en cada
`go test ./...`, y un repo sin integración real no prueba nada del ciclo de vida de la VM.

## Decisión

Un **único** test de integración "smoke": una spec sin paquetes ni servicios extra, que arranca, espera readiness,
ejecuta un check y se apaga (objetivo ~30 s). Todo lo demás se prueba con golden files y mocks:
render, validación, política, checks, manifest.

## Consecuencias

- `go test ./...` sigue siendo rápido; el test caro es uno y vale la pena.
- Los tests unitarios cubren la lógica determinista sin necesitar KVM.
- El smoke valida el contrato real (cloud-init + runner + verify) contra un fallo de integración que los mocks no ven.

## Alternativas descartadas

- **Suite amplia de integración**: lenta en cada corrida.
- **Sin test de integración**: el ciclo de vida de la VM queda sin probar hasta que alguien lo usa a mano.
