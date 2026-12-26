"""Validate actual product HTTP and audit messages against local frozen contracts."""
import json
import sys
from pathlib import Path
from jsonschema import Draft202012Validator, RefResolver
from check_contracts import ROOT, FORMATS, validator

wire = json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))
spec_path = ROOT / "api/openapi/public.yaml"
spec = json.loads(spec_path.read_text(encoding="utf-8"))
event_path = ROOT / "api/events/admin-operation-recorded.v1.json"
event = json.loads(event_path.read_text(encoding="utf-8"))
expected = {(method.upper(), path) for path, ops in spec["paths"].items()
            for method, op in ops.items() if op.get("x-implemented-task") == "BAS-005"}
success = set()
actions = set()
for key, value in wire.items():
    if key.startswith("event "):
        schema = event
        resolver = RefResolver(event_path.as_uri(), event)
        actions.add(value["payload"]["action"])
    else:
        method, path, status = key.split()
        schema = spec["paths"][path][method.lower()]["responses"][status]["content"]["application/json"]["schema"]
        resolver = RefResolver(spec_path.as_uri(), spec)
        if status.startswith("2"):
            success.add((method, path))
    assert Draft202012Validator(schema, resolver=resolver, format_checker=FORMATS).is_valid(value), key
assert len(expected) == 18 and success == expected, expected - success
assert len(actions) == 8, actions
audit = validator("api/schemas/bas.json", "AuditPayload")
for action, limit in [("category.update", 128), ("product.update", 255)]:
    payload = wire["event " + action]["payload"]
    for field in ("before_data", "after_data"):
        for n in (128, 129, 255, 256):
            changed = {**payload, field: {**payload[field], "name": "茶" * n}}
            assert audit.is_valid(changed) == (n <= limit), (action, field, n)
print("PASS: 16 product and category audit name boundaries")
print(f"PASS: {len(success)} product operations, {len(wire)-len(actions)} HTTP responses and {len(actions)} audit actions")
