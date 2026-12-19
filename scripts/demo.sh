#!/bin/sh
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

# GOPROXY=off impide que la demo de validación descargue módulos.
GOPROXY=off go run ./cmd/vmforge validate examples/smoke.yaml

cat <<'EOF'

Uso habitual:
  ./vmforge build "Servidor Ubuntu con Nginx y firewall denegado por defecto"
  ./vmforge build --from examples/smoke.yaml
  ./vmforge spec "Servidor Ubuntu con Nginx"
  ./vmforge validate examples/web-deploy.yaml
  ./vmforge verify smoke.qcow2
  ./vmforge manifest smoke.qcow2
  ./vmforge eval --suite prompts/

La validación anterior no llama al LLM ni descarga la imagen de Ubuntu.
EOF
