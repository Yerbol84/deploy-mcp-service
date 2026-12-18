#!/usr/bin/env python3
"""Проверка правил канона: уникальные ID, заполненные поля, рабочие doc-ссылки."""
import pathlib, re, sys

root = pathlib.Path(__file__).resolve().parent.parent
seen, errors, refs = {}, [], []
for path in sorted((root / "canon").glob("*.md")):
    for n, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        where = f"{path.name}:{n}"
        refs += [(r, where) for r in re.findall(r'IQD-[A-Z]+-\d{3}', line)]
        m = re.match(r'\| (IQD-[A-Z]+-\d{3}) \|', line)
        if not m:
            continue
        rid = m.group(1)
        cells = [c.strip() for c in re.split(r'(?<!\\)\|', line.strip())[1:-1]]
        if rid in seen:
            errors.append(f"{where}: повтор {rid} (уже {seen[rid]})")
        seen[rid] = where
        if len(cells) != 4 or not all(cells):
            errors.append(f"{where}: {rid}: нужны правило, обоснование, проверка")
errors += [f"{w}: ссылка на несуществующее {r}" for r, w in refs if r not in seen]
print("\n".join(errors) or f"OK: {len(seen)} правил")
sys.exit(1 if errors else 0)
