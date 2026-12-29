"""Check TRD-006 wire captures against published contracts."""
import json
import sys
from pathlib import Path

from check_trade_contracts import API, SPEC, cases, document, resolve


def main(path):
    wire = json.loads(path.read_text(encoding="utf8"))
    paths = resolve(document(SPEC), SPEC)["paths"]
    ops = {"POST": paths["/api/v1/orders/{order_no}/cancel"]["post"],
           "GET": paths["/admin/api/v1/orders/{order_no}/exceptions"]["get"]}
    for kind, name in (("OrderCloseRequested", "order-close-requested"), ("OrderClosed", "order-closed")):
        p = API / "events" / (name + ".v1.json")
        event = wire.pop(kind)
        assert event["payload"]["order_no"] == wire["POST 200"]["data"]["order_no"]
        cases(resolve(document(p), p), [event], [dict(event, payload={})])
    assert wire["GET 200"]["data"]["items"][0]["refund_no"]
    assert wire["POST 202"]["data"]["status"] == "CLOSING"
    assert wire["POST 200"]["data"]["closed_at"]
    for key, response in wire.items():
        method, code = key.split()
        op = ops[method]
        assert op["x-implemented-task"] == "TRD-006"
        cases(op["responses"][code]["content"]["application/json"]["schema"],
              [response], [dict(response, code="invalid")])
    print("PASS: cancel, exception list and both close events")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
