"""Offline schema, reference and positive/negative fixture validation."""
import copy
import json
import sys
from datetime import datetime
from pathlib import Path
from functools import lru_cache
import re
from urllib.parse import unquote, urlsplit
import yaml
from jsonschema import Draft202012Validator, FormatChecker, RefResolver

ROOT = Path(__file__).resolve().parents[1]
FORMATS = FormatChecker()


@FORMATS.checks("date-time", raises=ValueError)
def valid_datetime(value):
    if not isinstance(value, str):
        return True
    parsed = datetime.fromisoformat(value.replace("Z", "+00:00"))
    return parsed.tzinfo is not None


@FORMATS.checks("password-utf8-72", raises=UnicodeEncodeError)
def valid_password_bytes(value):
    return not isinstance(value, str) or len(value.encode("utf-8")) <= 72


@FORMATS.checks("mysql-text-utf8", raises=UnicodeEncodeError)
def valid_text_bytes(value):
    return not isinstance(value, str) or len(value.encode("utf-8")) <= 65535


@FORMATS.checks("uint64-id")
def valid_id(value):
    return not isinstance(value, str) or (value.isascii() and value.isdigit() and 0 < int(value) <= 18446744073709551615)


@lru_cache(maxsize=None)
def load_document(path):
    text = path.read_text(encoding="utf-8")
    try:
        return json.loads(text)
    except json.JSONDecodeError:
        return yaml.safe_load(text)


def check_references(node, path):
    """Resolve every local reference, including definitions never reached by examples."""
    if isinstance(node, dict):
        if "$ref" in node:
            uri = urlsplit(node["$ref"])
            assert not uri.scheme and not uri.netloc, "contracts must resolve offline"
            target_path = (path.parent / unquote(uri.path)).resolve() if uri.path else path
            assert target_path.is_relative_to(ROOT.resolve()), target_path
            target = load_document(target_path)
            for part in uri.fragment.lstrip("/").split("/") if uri.fragment else []:
                target = target[part.replace("~1", "/").replace("~0", "~")]
            assert isinstance(target, dict), node["$ref"]
        for value in node.values():
            check_references(value, path)
    elif isinstance(node, list):
        for value in node:
            check_references(value, path)


def check_bas_contracts(spec):
    from check_bas_contracts import check_boundaries, EXPECTED_OPERATIONS

    for path in (ROOT / "api").rglob("*.json"):
        document = json.loads(path.read_text(encoding="utf-8"))
        if "$schema" in document:
            Draft202012Validator.check_schema(document)
        check_references(document, path)
    spec_path = ROOT / "api/openapi/public.yaml"
    check_references(spec, spec_path)
    fixtures = json.loads((ROOT / "api/examples/bas.json").read_text(encoding="utf-8"))
    for name, sample in fixtures.items():
        validator("api/schemas/bas.json", name).validate(sample)
    event = json.loads((ROOT / "api/examples/admin-operation-recorded.v1.json").read_text(encoding="utf-8"))
    validator("api/events/admin-operation-recorded.v1.json").validate(event)
    actual = {(method.upper(), path) for path, methods in spec["paths"].items() for method in methods}
    assert actual == EXPECTED_OPERATIONS, (actual - EXPECTED_OPERATIONS, EXPECTED_OPERATIONS - actual)
    operation_ids = set()
    examples = 0
    for path, methods in spec["paths"].items():
        for method, operation in methods.items():
            assert operation["operationId"] not in operation_ids
            operation_ids.add(operation["operationId"])
            parameters = operation.get("parameters", [])
            assert len({(p['in'],p['name']) for p in parameters}) == len(parameters)
            assert {p['name'] for p in parameters if p['in']=='path' and p['required']} == set(re.findall(r'{([^}]+)}',path))
            expected_security = []
            if path.startswith('/admin/') and '/auth/' not in path:
                expected_security = [{'AdminBearer':[]}]
                expected_permission = 'audit.read' if path.endswith('/audit-logs') else ('product.read' if method=='get' else 'product.write')
                assert operation['x-permission'] == expected_permission
            elif '/users/me' in path or '/cart' in path:
                expected_security = [{'UserBearer':[]}]
            elif path.endswith('/logout'):
                expected_security = [{'AdminBearer' if path.startswith('/admin/') else 'UserBearer':[]}]
            assert operation['security'] == expected_security, path
            if expected_security:
                assert {'401','403'} <= operation['responses'].keys()
            for parameter in parameters:
                Draft202012Validator.check_schema(parameter['schema'])
                if 'default' in parameter['schema']:
                    Draft202012Validator(parameter['schema']).validate(parameter['schema']['default'])
            bodies = [operation['requestBody']] if 'requestBody' in operation else []
            bodies += list(operation['responses'].values())
            for body in bodies:
                media = body['content']['application/json']
                schema = media['schema']
                Draft202012Validator.check_schema(schema)
                v = Draft202012Validator(schema, resolver=RefResolver(spec_path.as_uri(), spec), format_checker=FORMATS)
                v.validate(media['example'])
                examples += 1
            if method in {'post','patch','put'} and operation.get('x-permission')=='product.write':
                assert 'reason' in operation['requestBody']['content']['application/json']['example']
            if operation['operationId'].endswith(('Login','Refresh')):
                assert operation['responses']['200']['headers']['Cache-Control']['schema']['const']=='no-store'
            if '429' in operation['responses']:
                assert 'Retry-After' in operation['responses']['429']['headers']
    negative_count = check_boundaries(validator, fixtures, event)
    print(f"PASS: BAS-001 {len(actual)} operations, {len(fixtures)} typed examples, {examples} HTTP examples, {negative_count} boundary/rejection cases; offline references and permissions")


@lru_cache(maxsize=None)
def validator(path, fragment=""):
    path = ROOT / path
    schema = json.loads(path.read_text(encoding="utf-8"))
    Draft202012Validator.check_schema(schema)
    resolver = RefResolver(path.as_uri(), schema)
    target = schema if not fragment else schema["$defs"][fragment]
    return Draft202012Validator(target, resolver=resolver, format_checker=FORMATS)


def run():
    timestamp = "2026-11-11T00:00:00.123Z"
    cases = [
        ("api/schemas/common.json", "Success", {"code": "OK", "message": "success", "data": {}, "request_id": "req", "timestamp": timestamp}),
        ("api/schemas/common.json", "Failure", {"code": "INTERNAL_ERROR", "message": "内部错误", "details": {}, "request_id": "req", "timestamp": timestamp}),
        ("api/schemas/common.json", "Page", {"items": [], "page": 1, "page_size": 20, "total": 0}),
        ("api/events/envelope.json", "", {"event_id": "12345678-1234-1234-1234-123456789abc", "event_type": "ContractChecked", "event_version": 1, "occurred_at": timestamp, "producer": "contract_test", "aggregate_type": "Fixture", "aggregate_id": "18446744073709551615", "trace_id": "", "payload": {"amount": 18446744073709551615}}),
    ]
    count = 0
    for path, fragment, valid in cases:
        v = validator(path, fragment)
        v.validate(valid)
        for key in valid:
            bad = copy.deepcopy(valid)
            del bad[key]
            assert not v.is_valid(bad), (fragment, key)
            count += 1
        for key, value in {"timestamp": "bad", "occurred_at": "2026-02-30T00:00:00.000Z", "event_version": 0, "aggregate_id": 123, "payload": [], "page": 0, "items": None}.items():
            if key in valid:
                bad = dict(valid, **{key: value})
                assert not v.is_valid(bad), key
                count += 1
    assert validator("api/schemas/common.json", "ID").is_valid("ORDER-1")
    assert not validator("api/schemas/common.json", "ID").is_valid(123)
    money = validator("api/schemas/common.json", "Money")
    money.validate(18446744073709551615)
    for invalid in [-1, 18446744073709551616, 0.5]:
        assert not money.is_valid(invalid)
    spec = yaml.safe_load((ROOT / "api/openapi/public.yaml").read_text(encoding="utf-8"))
    assert spec["openapi"] == "3.1.0"
    for component in spec["components"]["schemas"].values():
        file, fragment = component["$ref"].split("#/$defs/")
        validator(str((ROOT / "api/openapi" / file).resolve().relative_to(ROOT)), fragment)
    check_bas_contracts(spec)
    print(f"PASS: schema/reference checks, {len(cases)} positive fixtures, {count} negative mutations, integer boundaries")
    if len(sys.argv) == 2:
        output = Path(sys.argv[1]).read_text(encoding="utf-8-sig")
        lines = [line.split("WIRE_FIXTURES=", 1)[1] for line in output.splitlines() if "WIRE_FIXTURES=" in line]
        assert len(lines) == 1, "missing/duplicate Go wire fixture output"
        fixtures = json.loads(lines[0])
        assert set(fixtures) == {"Success", "Failure", "Page", "Envelope"}
        for name, value in fixtures.items():
            v = validator("api/events/envelope.json") if name == "Envelope" else validator("api/schemas/common.json", name)
            v.validate(value)
        print("PASS: all four actual Go-serialized fixtures satisfy schemas")


if __name__ == "__main__":
    run()
