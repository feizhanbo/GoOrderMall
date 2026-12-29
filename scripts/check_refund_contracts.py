"""Check real refund API, audit and money event captures."""
import json
import re
import sys
from pathlib import Path
from check_trade_contracts import API, SPEC, cases, document, resolve


def check(path):
    captures = json.loads(path.read_text(encoding="utf8"))
    spec = resolve(document(SPEC), SPEC)
    paths = spec["paths"]
    notice = paths["/callbacks/v1/refunds/{channel}"]["post"]["requestBody"]
    cases(notice["content"]["application/json"]["schema"], [captures.pop("notice")], [])
    events = 0
    for key, obj in captures.items():
        if key == "event" or key.startswith("audit "):
            name = "refund-succeeded" if key == "event" else "admin-operation-recorded"
            p = API / "events" / (name + ".v1.json")
            cases(resolve(document(p), p), [obj], [dict(obj, payload={})])
            events += 1
            continue
        method, uri, code = key.split()
        uri = re.sub(r"(?<=/orders/)[0-9a-f]{32}", "{order_no}", uri)
        uri = re.sub(r"(?<=/refunds/)[0-9a-f]{32}", "{refund_no}", uri)
        uri = uri.replace("/callbacks/v1/refunds/MOCK", "/callbacks/v1/refunds/{channel}")
        op = paths[uri][method.lower()]
        assert op["x-implemented-task"] == "TRD-007"
        schema = op["responses"][code]["content"]["application/json"]["schema"]
        cases(schema, [obj], [dict(obj, code="invalid")])
    assert events >= 6
    print("PASS refund notice,", len(captures) - events, "responses,", events, "events")


if __name__ == "__main__":
    check(Path(sys.argv[1]))
