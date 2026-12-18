#!/usr/bin/env python3
"""Проверяет эталонный манифест, негативные примеры и инварианты ledger. Нужен пакет jsonschema."""
import copy, json, pathlib, re, sqlite3, jsonschema

root = pathlib.Path(__file__).resolve().parent.parent
schema = json.loads((root / "schemas/aq-deploy-v1.schema.json").read_text())
jsonschema.Draft202012Validator.check_schema(schema)
v = jsonschema.Draft202012Validator(schema)
doc = (root / "canon/03_APP_TYPES_AND_MANIFEST.md").read_text()
ex = json.loads(re.search(r"```json\n(.*?)```", doc, re.S).group(1))
assert not list(v.iter_errors(ex)), [e.message for e in v.iter_errors(ex)]

bad = [
    lambda m: m.update(privileged=True),
    lambda m: m.pop("db"),
    lambda m: m["artifact"].update(digest="latest"),
    lambda m: m.update(volumes=[{"name": "ab", "target": "/proc/x", "mode": "rw", "backup": True}]),
    lambda m: m.update(profile="stateless_web_api"),
    lambda m: m["env"][0].update(secret_ref="billing-service/x"),
    lambda m: m["network"].pop("egress"),
    lambda m: m["db"].pop("resources"),
    lambda m: m["processes"][0].pop("healthcheck"),
]
for n, f in enumerate(bad):
    m = copy.deepcopy(ex); f(m)
    assert not v.is_valid(m), f"негативный пример {n} принят"

db = sqlite3.connect(":memory:")
db.executescript((root / "schemas/ledger.sql").read_text())
def refused(sql, args=()):
    try:
        db.execute(sql, args)
    except sqlite3.DatabaseError:
        return True
    return False
db.execute("insert into audit_log(actor_id,key_role,tool_name,result,timestamp,trace_id,prev_hash,hash)"
           " values('a','monitor','t','ok','n','x',x'00',x'01')")
assert refused("delete from audit_log") and refused("update audit_log set result='no'")
db.execute("insert into products values('p1','stateless_web_api','signed',0,null,'n')")
db.execute("insert into products values('p2','stateless_web_api','signed',0,null,'n')")
q = ("insert into operations(operation_id,product_id,kind,status,actor_id,idempotency_key,request_hash,"
     "started_at,updated_at) values(?,'p1','deploy',?,'a',?,'h','n','n')")
db.execute(q, ("1", "NEEDS_HUMAN", "k1"))
assert refused(q, ("2", "QUEUED", "k2")), "NEEDS_HUMAN не блокирует новую операцию"
db.execute("insert into grants values('p1','domain','a.example.com','admin','n')")
assert refused("insert into grants values('p2','domain','a.example.com','admin','n')")
print(f"OK: манифест, {len(bad)} негативных примеров, ограничения ledger")
