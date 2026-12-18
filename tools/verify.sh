#!/bin/sh
set -e
cd "$(dirname "$0")/.."
python3 tools/lint_canon.py
python3 spec/state_model.py
python3 tools/check_schemas.py
