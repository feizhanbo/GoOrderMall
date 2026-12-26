"""Check real responses from two API processes against the BAS-006 contract."""
import json
import sys
from pathlib import Path

from jsonschema import Draft202012Validator, RefResolver
from check_contracts import ROOT, FORMATS

path = ROOT / "api/openapi/public.yaml"
spec = json.loads(path.read_text(encoding="utf-8"))
fixtures = json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))
expected = {(method.upper(), route) for route, operations in spec["paths"].items()
            for method, operation in operations.items()
            if operation.get("x-implemented-task") == "BAS-006"}
seen = set()
for label, body in fixtures.items():
    method, route, status, _ = label.split()
    operation = spec["paths"][route][method.lower()]
    schema = operation["responses"][status]["content"]["application/json"]["schema"]
    check = Draft202012Validator(schema, resolver=RefResolver(path.as_uri(), spec),
                                 format_checker=FORMATS)
    assert check.is_valid(body), label
    seen.add((method, route, status))
assert len(expected) == 4
for method, route in expected:
    for status in ("200", "400", "401"):
        assert (method, route, status) in seen, (method, route, status)
assert {"404", "409", "503"} <= {status for _, _, status in seen}
print(f"PASS: 4 cart operations, {len(fixtures)} real HTTP responses across API restart")
